#!/usr/bin/env bash
#
# Records real Syft, Grype and Trivy output for the fixture trees in
# trees.txtar (IMPL-0007 1.12). Run from this directory; needs Docker
# and network access (Grype's database, Trivy's checks bundle).
#
#   ./record.sh
#
# Writes syft/<tree>.cdx.json, grype/<tree>.json, trivy/<tree>.json,
# grype/db-status.json and trivy/secret.json (a planted fake secret).
# The mixed tree gets the same planted secret beside its package and
# Terraform file, for the scan e2e (IMPL-0007 21.1).
# The images are the pins below; change them together with the goldens.

set -euo pipefail

# renovate: datasource=docker depName=ghcr.io/anchore/syft
readonly SYFT="ghcr.io/anchore/syft:v1.57.2@sha256:e97e20b6e6d1699c60296b66ab337941724f9bd06ac279d893eda89601fc4b2a"
# renovate: datasource=docker depName=ghcr.io/anchore/grype
readonly GRYPE="ghcr.io/anchore/grype:v0.122.1@sha256:661583704a253c0448ed63998b5ea2cd9d5a76ee71eedc4aed439b8ce3e93a1c"
# renovate: datasource=docker depName=ghcr.io/aquasecurity/trivy
readonly TRIVY="ghcr.io/aquasecurity/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36"

readonly TREES=(go node python terraform mixed)

# The planted secret's body: GitHub token-shaped, and fake.
readonly FAKE_TOKEN="boopFakeToken0123456789abcdefghijklm"

#######################################
# Unpacks a txtar archive into a directory.
# Arguments:
#   Archive path, destination directory.
#######################################
unpack() {
  awk -v dir="$2" '
    /^-- .* --$/ {
      file = dir "/" $2
      sub(/\/[^\/]*$/, "", $2)
      system("mkdir -p \"" dir "/" $2 "\"")
      printf "" > file
      next
    }
    file != "" { print >> file }
  ' "$1"
}

main() {
  # Global, so the EXIT trap still sees it after main returns.
  work="$(mktemp -d)"
  trap 'rm -rf "${work}"' EXIT

  unpack trees.txtar "${work}/trees"
  mkdir -p syft grype trivy

  # The secret is written here, not kept in trees.txtar, so no
  # token-shaped text is committed: Trivy's own output redacts it.
  printf 'GITHUB_TOKEN=ghp_%s\n' "${FAKE_TOKEN}" >"${work}/trees/mixed/prod.env"

  # Named volumes keep Grype's database and Trivy's bundle between runs.
  local tree
  for tree in "${TREES[@]}"; do
    docker run --rm -v "${work}/trees/${tree}:/src:ro" \
      "${SYFT}" scan dir:/src -o cyclonedx-json >"syft/${tree}.cdx.json"

    docker run --rm -v "${PWD}/syft:/in:ro" \
      -v boop-grype-db:/cache -e GRYPE_DB_CACHE_DIR=/cache \
      "${GRYPE}" "sbom:/in/${tree}.cdx.json" -o json >"grype/${tree}.json"

    docker run --rm -v "${work}/trees/${tree}:/src:ro" \
      -v boop-trivy-cache:/root/.cache \
      "${TRIVY}" fs --quiet --scanners misconfig,secret,license \
      --format json /src >"trivy/${tree}.json"
  done

  docker run --rm -v boop-grype-db:/cache -e GRYPE_DB_CACHE_DIR=/cache \
    "${GRYPE}" db status -o json >grype/db-status.json

  # Likewise the secret tree.
  mkdir -p "${work}/trees/secret"
  printf 'GITHUB_TOKEN=ghp_%s\n' "${FAKE_TOKEN}" >"${work}/trees/secret/prod.env"
  docker run --rm -v "${work}/trees/secret:/src:ro" \
    -v boop-trivy-cache:/root/.cache \
    "${TRIVY}" fs --quiet --scanners misconfig,secret,license \
    --format json /src >trivy/secret.json
}

main "$@"
