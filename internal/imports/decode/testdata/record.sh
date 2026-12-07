#!/usr/bin/env bash
#
# Records the documents the import decoders' golden tests read
# (IMPL-0007 10.2): Syft's SPDX, Grype's and Trivy's CycloneDX with a
# vulnerabilities section, and Trivy's SARIF, over the fixture trees of
# internal/scan/testdata/trees.txtar. Run from this directory; needs
# Docker and network access (Grype's database, Trivy's databases).
#
#   ./record.sh
#
# The images are the pins of internal/scan/testdata/record.sh; change
# them together with the goldens.

set -euo pipefail

# renovate: datasource=docker depName=ghcr.io/anchore/syft
readonly SYFT="ghcr.io/anchore/syft:v1.57.2@sha256:e97e20b6e6d1699c60296b66ab337941724f9bd06ac279d893eda89601fc4b2a"
# renovate: datasource=docker depName=ghcr.io/anchore/grype
readonly GRYPE="ghcr.io/anchore/grype:v0.122.1@sha256:661583704a253c0448ed63998b5ea2cd9d5a76ee71eedc4aed439b8ce3e93a1c"
# renovate: datasource=docker depName=ghcr.io/aquasecurity/trivy
readonly TRIVY="ghcr.io/aquasecurity/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36"

readonly TREES="../../../scan/testdata/trees.txtar"
readonly SBOMS="../../../scan/testdata/syft"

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

  unpack "${TREES}" "${work}/trees"
  mkdir -p syft grype trivy

  docker run --rm -v "${work}/trees/node:/src:ro" \
    "${SYFT}" scan dir:/src -o spdx-json >syft/node.spdx.json

  docker run --rm -v "${PWD}/${SBOMS}:/in:ro" \
    -v boop-grype-db:/cache -e GRYPE_DB_CACHE_DIR=/cache \
    "${GRYPE}" sbom:/in/node.cdx.json -o cyclonedx-json >grype/node.cdx.json

  docker run --rm -v "${work}/trees/node:/src:ro" \
    -v boop-trivy-cache:/root/.cache \
    "${TRIVY}" fs --quiet --scanners vuln \
    --format cyclonedx /src >trivy/node.cdx.json

  docker run --rm -v "${work}/trees/terraform:/src:ro" \
    -v boop-trivy-cache:/root/.cache \
    "${TRIVY}" fs --quiet --scanners misconfig \
    --format sarif /src >trivy/terraform.sarif.json
}

main "$@"
