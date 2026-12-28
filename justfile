# boop — task runner
#
# Project automation via just — the single task runner for this repo.
# go/k8s copy of the shared go justfile with release-train adjustments:
# no manual tag recipe (the release workflow cuts tags from PR labels),
# and local builds stamp main.date alongside version/commit.

set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

# Optional recipe modules — present in this blueprint; the import is
# skipped silently when the file is absent.
import? 'docker.just'
import? 'helm.just'
import? 'ui.just'

project_name      := "boop"
binary_name       := "boopd"
stub_image        := "ghcr.io/donaldgifford/boopd-stub-renovate:dev"
stub_github_image := "ghcr.io/donaldgifford/boopd-stub-github:dev"
stub_oidc_image   := "ghcr.io/donaldgifford/boopd-stub-oidc:dev"
stub_otlp_image   := "ghcr.io/donaldgifford/boopd-stub-otlp:dev"
# The store e2e's Postgres, pinned like internal/store/storetest's.
e2e_postgres_image := "postgres:17.12-alpine"
# The store setup e2e's Postgres and the chart's store.setup.image
# (storetest.SetupImage).
e2e_setup_image    := "postgres:18.4"
project_owner     := "donaldgifford"
go_package        := "github.com/" + project_owner + "/" + project_name
build_dir         := "build"
bin_dir           := build_dir + "/bin"
coverage_out      := "coverage.out"
allowed_licenses  := "Apache-2.0,MIT,BSD-2-Clause,BSD-3-Clause,ISC,MPL-2.0,Unlicense"
# Modules go-licenses cannot classify. nexus-proto-annotations (via
# go.temporal.io/api) is MIT upstream, but its v0.1.0 module zip carries
# no LICENSE file. Keep in step with .github/workflows/license-check.yml.
license_ignore    := "github.com/nexus-rpc/nexus-proto-annotations"
goimports_local   := "github.com/" + project_owner

# Version info derived from git; falls back to dev when not in a repo or tag-less.
commit_hash := `git rev-parse --short HEAD 2>/dev/null || echo unknown`
version     := `git describe --tags --always --dirty 2>/dev/null || echo dev`
build_date  := `date -u +%Y-%m-%dT%H:%M:%SZ`

# Default: list recipes
_default:
    @just --list --unsorted

# ─── Build ──────────────────────────────────────────────────────────

# Build everything (core)
[group('build')]
build: build-core

# Build the core binary into build/bin/boopd
[group('build')]
build-core:
    @mkdir -p {{ bin_dir }}
    @go build -ldflags "-X main.version={{ version }} -X main.commit={{ commit_hash }} -X main.date={{ build_date }}" \
        -o {{ bin_dir }}/{{ binary_name }} ./cmd/{{ binary_name }}
    @echo "✓ Core binaries built"

# Regenerate internal/renovate/unsafe/zz_generated.go from the chart's
# pinned Renovate image (IMPL-0006 task 2.2): copies the image's dist and
# package.json out of a created (never started) container
[group('build')]
generate-unsafe:
    #!/usr/bin/env bash
    set -euo pipefail
    image="$(sed -n 's/^    image: \(ghcr.io\/renovatebot\/renovate:.*\)$/\1/p' charts/boopd/values.yaml)"
    work="$(mktemp -d)"
    cid="$(docker create "${image}")"
    trap 'docker rm -f "${cid}" >/dev/null; rm -rf "${work}"' EXIT
    docker cp -q "${cid}:/usr/local/renovate/dist" "${work}/dist"
    docker cp -q "${cid}:/usr/local/renovate/package.json" "${work}/package.json"
    go run ./cmd/renovate-unsafe-gen -dist "${work}/dist" -image "${image}"

# Remove build artifacts and the Go build cache
[group('build')]
clean:
    @rm -rf {{ bin_dir }}/
    @rm -f {{ coverage_out }}
    @go clean -cache
    @find . -name "*.test" -delete
    @echo "✓ Cleaned build artifacts"

# ─── Run ────────────────────────────────────────────────────────────

# Build then run the service from the local bin
[group('run')]
run: build
    @{{ bin_dir }}/{{ binary_name }}

# e.g. just temporal workflow list --namespace boopd
# Run the temporal CLI through temporal-oidc (installed by nix-config)
[group('run')]
[positional-arguments]
temporal *args:
    @command -v temporal-oidc >/dev/null || { echo "temporal-oidc not on PATH (nix-config home/common/temporal-oidc.nix)" >&2; exit 1; }
    @temporal-oidc "$@"

# ─── Test ───────────────────────────────────────────────────────────

# Run all tests with the race detector
[group('test')]
test:
    @go test -v -race ./...

# Run all tests (core + plugins)
[group('test')]
test-all: test

# Run the integration tests (build tag `integration`): they start the
# Temporal CLI's dev server, downloaded once per machine at the version
# pinned in internal/temporal/temporaltest, and a Postgres container
# (internal/store/storetest), so they need Docker.
[group('test')]
test-integration:
    @go test -v -race -count=1 -tags integration ./...

# Run the Renovate drift test (build tag `renovate`, IMPL-0006 2.3): the
# chart's pinned image must agree with internal/renovate/unsafe's
# generated file. Needs Docker.
[group('test')]
test-renovate:
    @go test -v -count=1 -tags renovate -run TestDrift ./internal/renovate/unsafe/

# Run the e2e suite in the local k3d cluster: the stub Renovate and
# GitHub images, and the boopd image the chart e2e installs
[group('test')]
e2e: k3d-up
    @NPM_TOKEN="${NPM_TOKEN:-$(gh auth token)}" docker buildx bake --load boopd boopd-scan stub-renovate stub-github stub-oidc stub-otlp stub-scanner
    @docker pull --quiet {{ e2e_postgres_image }}
    @docker pull --quiet {{ e2e_setup_image }}
    @# One image per import: a batch import has left stale images in the node.
    @for image in {{ stub_image }} {{ stub_github_image }} {{ stub_oidc_image }} {{ stub_otlp_image }} \
        {{ e2e_postgres_image }} {{ e2e_setup_image }} ghcr.io/donaldgifford/boopd:dev \
        ghcr.io/donaldgifford/boopd-scan:dev ghcr.io/donaldgifford/boopd-stub-scanner:dev; do \
        k3d image import "$image" --cluster {{ project_name }}; done
    @KUBECONFIG="$(k3d kubeconfig write {{ project_name }})" \
        go test -v -count=1 -timeout 15m -tags e2e ./test/e2e/...

# TestUI_Playwright (IMPL-0005 14.3) and TestUI_Tracing (IMPL-0009) after
# `just e2e` has imported the rest; needs Bun and Playwright's Chromium
# (`bunx playwright install chromium`).
# Run the UI's Playwright flows against the k3d stack with boopd-ui
[group('test')]
e2e-ui: k3d-up ui-docker-build
    @k3d image import ghcr.io/donaldgifford/boopd-ui:dev --cluster {{ project_name }}
    @KUBECONFIG="$(k3d kubeconfig write {{ project_name }})" BOOPD_E2E_UI=1 \
        go test -v -count=1 -timeout 25m -tags e2e -run 'TestUI_Playwright|TestUI_Tracing' ./test/e2e/...

# TestRenovate_GeneratedRuleDryRun (IMPL-0007 13.7) and
# TestRenovate_PolicyGateDryRun (15.11): the chart's pinned Renovate, in
# dry run on its local platform, proves a generated package rule labels
# exactly its update, and a gate policy's config releases exactly its
# release set past the repository's own limit. Needs Docker and the npm
# registry; no cluster, and nothing is written to GitHub.
# Run the pinned Renovate over a fixture with boopd's generated rules
[group('test')]
e2e-renovate:
    #!/usr/bin/env bash
    set -euo pipefail
    image="$(sed -n 's/^    image: \(ghcr.io\/renovatebot\/renovate:.*\)$/\1/p' charts/boopd/values.yaml)"
    docker image inspect "$image" >/dev/null 2>&1 || docker pull --quiet "$image"
    BOOPD_E2E_RENOVATE=1 go test -v -count=1 -timeout 15m -tags e2e -run 'TestRenovate_(GeneratedRule|PolicyGate|Tracing)DryRun' ./test/e2e/...

# The real scanner images over the fixture trees (build tag `scanners`,
# IMPL-0007 21.5): the runners examples/boopd.hcl pins and boop-trivy,
# run as boopd runs them, parsed by boopd's parsers. Needs Docker and the
# network (Grype's database); CI's "Real Scanners" job, which does not
# gate merges.
# Run the real scanners over the fixture trees
[group('test')]
test-scanners:
    @docker buildx bake --load boop-trivy
    @go test -v -count=1 -timeout 20m -tags scanners -run TestRealScanners ./internal/scan/

# The golden set against a real endpoint, recorded in Langfuse as a run
# of the boopd-golden dataset (IMPL-0009 8.3, DESIGN-0014). Everything
# comes from the caller's environment, never a file: BOOPD_GOLDEN_URL,
# _PROVIDER, _MODEL, _KEY_FILE (and _COMMIT to name the run's commit),
# LANGFUSE_BASE_URL, LANGFUSE_PUBLIC_KEY, LANGFUSE_SECRET_KEY and
# BOOPD_LANGFUSE_PROJECT_ID. With the keys in 1Password, an env file of
# op:// references keeps them out of the shell:
#
#   op run --env-file=golden.env -- just golden-langfuse
#
# Run the golden set against an endpoint, recorded in Langfuse
[group('test')]
golden-langfuse:
    #!/usr/bin/env bash
    set -euo pipefail
    for v in BOOPD_GOLDEN_URL LANGFUSE_BASE_URL LANGFUSE_PUBLIC_KEY LANGFUSE_SECRET_KEY BOOPD_LANGFUSE_PROJECT_ID; do
      if [[ -z "${!v:-}" ]]; then
        echo "golden-langfuse: set ${v}" >&2
        exit 1
      fi
    done
    go test -count=1 -v -timeout 30m -run '^TestGolden_Endpoint$' ./internal/classify/

# Delete the k3d cluster the e2e suite runs in
[group('test')]
e2e-down: k3d-down

# Run tests for a single package: just test-pkg ./pkg/foo
[group('test')]
test-pkg pkg:
    @go test -v -race {{ pkg }}

# Run tests with a coverage profile written to coverage.out
[group('test')]
test-coverage:
    @go test -v -race -coverprofile={{ coverage_out }} ./...

# Run tests and open the HTML coverage report
[group('test')]
test-report:
    @go test -coverprofile={{ coverage_out }} ./...
    @go tool cover -html={{ coverage_out }}

# ─── Lint & format ─────────────────────────────────────────────────

# Run golangci-lint
[group('lint')]
lint:
    @golangci-lint run ./...

# Run golangci-lint with --fix
[group('lint')]
lint-fix:
    @golangci-lint run --fix ./...

# Lint api/openapi.yaml with vacuum and fail on internal/api/gen drift
[group('lint')]
lint-api: generate-api
    vacuum lint --ruleset api/vacuum.yaml --details api/openapi.yaml
    git diff --exit-code -- internal/api/gen

# Vet the store's queries with sqlc and fail on internal/store/db drift
[group('lint')]
lint-sql: generate-sql
    cd internal/store && go tool sqlc vet
    git diff --exit-code -- internal/store/db

# Generate the store's query package (internal/store/db) with sqlc
[group('generate')]
generate-sql:
    cd internal/store && go tool sqlc generate

# Generate internal/api/gen from api/openapi.yaml with oapi-codegen
[group('generate')]
generate-api:
    go tool oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml

# Verify the golangci-lint configuration
[group('lint')]
lint-config:
    @golangci-lint config verify

# Lint GitHub Actions workflows
[group('lint')]
lint-actions:
    @actionlint

# Check release.yml's SLSA image references against its env (issue #8)
[group('lint')]
lint-release-refs:
    @scripts/check-release-refs.sh

# Format code with gofmt + goimports
[group('lint')]
fmt:
    @gofmt -s -w .
    @goimports -w -local {{ goimports_local }} .

# ─── License compliance ─────────────────────────────────────────────

# Check dependency licenses against the allow list
[group('license')]
license-check:
    @go-licenses check ./... --allowed_licenses={{ allowed_licenses }} --ignore {{ license_ignore }}

# Generate CSV report of all dependency licenses
[group('license')]
license-report:
    @go-licenses report ./... --template=.github/licenses-csv.tpl

# ─── Release ────────────────────────────────────────────────────────
# No manual tag recipe here on purpose: the release train cuts tags
# from the merged PR's semver label. Merge with a major/minor/patch
# label to release; dont-release to skip.

# Validate the goreleaser config
[group('release')]
release-check:
    @goreleaser check

# Snapshot release locally (no publish, no sign)
[group('release')]
release-local:
    @goreleaser release --snapshot --clean --skip=publish

# ─── Composite gates ────────────────────────────────────────────────

# Pre-commit gate: lint + test
[group('gate')]
check: lint test
    @echo "✓ Pre-commit checks passed"

# Full CI gate: lint + test + build + license-check
[group('gate')]
ci: lint test build license-check
    @echo "✓ CI pipeline complete"
