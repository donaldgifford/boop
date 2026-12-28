// docker-bake.hcl — multi-arch build pipeline for boop.
//
// Targets:
//   - default: local single-arch build (used by `docker buildx bake`)
//   - ci:      linux/amd64 build + push of `:dev-ci` for PR validation
//   - release: multi-arch build + push to GHCR (CI only, gated on tag)
//   - boopd-scan-release, boop-trivy-release: the same for the two
//     security images, each built, signed and attested by its own job in
//     the release workflow, with the same tag as boopd
//   - ui-dev, ui-ci, ui-release: the same three for boopd-ui (ui/), with
//     the same tag as boopd
//   - boopd-scan, boopd-scan-ci: boopd-scan's image (the Dockerfile's
//     boopd-scan stage), in the default and ci groups
//   - boop-trivy, boop-trivy-ci: Trivy with its checks bundle baked in
//     (images/boop-trivy), in the default and ci groups
//
// CI workflow consumes this via docker/bake-action@v6 with the `targets`
// input. The release workflow merges in tag-derived image refs from
// docker/metadata-action's bake-file outputs.

variable "REGISTRY" {
  default = "ghcr.io/donaldgifford/boopd"
}

variable "SCAN_REGISTRY" {
  default = "ghcr.io/donaldgifford/boopd-scan"
}

variable "TRIVY_REGISTRY" {
  default = "ghcr.io/donaldgifford/boop-trivy"
}

variable "UI_REGISTRY" {
  default = "ghcr.io/donaldgifford/boopd-ui"
}

variable "TAG" {
  default = "dev"
}

variable "VERSION" {
  default = "0.0.0-dev"
}

variable "COMMIT" {
  default = "none"
}

variable "DATE" {
  default = "unknown"
}

group "default" {
  targets = ["boopd", "boopd-scan", "boop-trivy"]
}

group "ci" {
  targets = ["boopd-ci", "boopd-scan-ci", "boop-trivy-ci"]
}

group "release" {
  targets = ["boopd-release"]
}

target "_common" {
  context    = "."
  dockerfile = "Dockerfile"
  args = {
    VERSION = "${VERSION}"
    COMMIT  = "${COMMIT}"
    DATE    = "${DATE}"
  }
  labels = {
    "org.opencontainers.image.source"      = "https://github.com/donaldgifford/boop"
    "org.opencontainers.image.licenses"    = "Apache-2.0"
    "org.opencontainers.image.description" = "Give your repo a little boop"
  }
}

// Stub providing default `tags` for local `docker buildx bake`. CI
// runs override this target via docker/metadata-action's
// bake-file-tags output so the bake pushes the same semver-derived
// image refs the metadata-action emits — which is what cosign then
// signs in the next step. The release target inherits from this and
// does NOT declare tags itself, so the override actually takes
// effect (with HCL inheritance, a child's tags list replaces the
// parent's, not extends it).
target "docker-metadata-action" {
  tags = [
    "${REGISTRY}:${TAG}",
    "${REGISTRY}:latest",
  ]
}

// No platforms pin — local builds target the host platform, so the
// image runs natively in a local k3d cluster on both amd64 and arm64
// hosts (`just k3d-install`).
target "boopd" {
  inherits = ["_common"]
  tags     = ["${REGISTRY}:${TAG}"]
}

// CI builds are linux/amd64 only — emulated arm64 builds via QEMU on
// GitHub's ubuntu-latest runners take ~25 min and dominate PR feedback
// time. Multi-arch coverage is restored in the release target, which
// runs only on tag pushes.
target "boopd-ci" {
  inherits  = ["_common"]
  tags      = ["${REGISTRY}:${TAG}-ci"]
  platforms = ["linux/amd64"]
}

// boopd-scan (ADR-0010 as amended 2026-12-02): the Dockerfile's
// boopd-scan stage, from the same build and with the same tag as boopd.
// Released by boopd-scan-release below (IMPL-0007 21.6).
target "boopd-scan" {
  inherits = ["_common"]
  target   = "boopd-scan"
  tags     = ["${SCAN_REGISTRY}:${TAG}"]
}

target "boopd-scan-ci" {
  inherits  = ["_common"]
  target    = "boopd-scan"
  tags      = ["${SCAN_REGISTRY}:${TAG}-ci"]
  platforms = ["linux/amd64"]
}

// boop-trivy (DESIGN-0007 § Databases and offline operation): the
// trivy runner's image, with the same tag as boopd. Released by
// boop-trivy-release below (IMPL-0007 21.6). Trivy is upstream's binary,
// so VERSION/COMMIT/DATE are stamped as labels, not build args.
target "_trivy" {
  context    = "images/boop-trivy"
  dockerfile = "Dockerfile"
  labels = {
    "org.opencontainers.image.source"      = "https://github.com/donaldgifford/boop"
    "org.opencontainers.image.licenses"    = "Apache-2.0"
    "org.opencontainers.image.description" = "Trivy with its checks bundle, for boopd-scan"
    "org.opencontainers.image.version"     = "${VERSION}"
    "org.opencontainers.image.revision"    = "${COMMIT}"
    "org.opencontainers.image.created"     = "${DATE}"
  }
}

target "boop-trivy" {
  inherits = ["_trivy"]
  tags     = ["${TRIVY_REGISTRY}:${TAG}"]
}

target "boop-trivy-ci" {
  inherits  = ["_trivy"]
  tags      = ["${TRIVY_REGISTRY}:${TAG}-ci"]
  platforms = ["linux/amd64"]
}

target "boopd-release" {
  inherits = ["_common", "docker-metadata-action"]
  // tags intentionally omitted — they come from docker-metadata-action
  // (defaults for local bake; CI overrides via metadata-action).
  platforms = [
    "linux/amd64",
    "linux/arm64",
  ]
  output = ["type=registry"]
}

// The security images' release targets (IMPL-0007 21.6). Not in the
// release group: the release workflow's image job builds that group and
// reads boopd-release's digest from it, while image-scan and image-trivy
// build these with their own tags from docker/metadata-action
// (bake-target docker-metadata-action-scan / -trivy), sign the digest
// with cosign and attest it with SLSA, as for boopd. The defaults below
// serve a local `docker buildx bake --print`.
target "docker-metadata-action-scan" {
  tags = [
    "${SCAN_REGISTRY}:${TAG}",
    "${SCAN_REGISTRY}:latest",
  ]
}

target "boopd-scan-release" {
  inherits = ["_common", "docker-metadata-action-scan"]
  target   = "boopd-scan"
  platforms = [
    "linux/amd64",
    "linux/arm64",
  ]
  output = ["type=registry"]
}

target "docker-metadata-action-trivy" {
  tags = [
    "${TRIVY_REGISTRY}:${TAG}",
    "${TRIVY_REGISTRY}:latest",
  ]
}

target "boop-trivy-release" {
  inherits = ["_trivy", "docker-metadata-action-trivy"]
  platforms = [
    "linux/amd64",
    "linux/arm64",
  ]
  output = ["type=registry"]
}

// boopd-ui (IMPL-0005 11.7). The design system installs from GitHub
// Packages, so the build needs NPM_TOKEN: it is read from the caller's
// environment as a build secret and mounted into the two installs only
// (ui/Dockerfile). `just ui-docker-build` passes it.
target "_ui" {
  context    = "ui"
  dockerfile = "Dockerfile"
  secret     = ["id=NPM_TOKEN,env=NPM_TOKEN"]
  labels = {
    "org.opencontainers.image.source"      = "https://github.com/donaldgifford/boop"
    "org.opencontainers.image.licenses"    = "Apache-2.0"
    "org.opencontainers.image.description" = "boop's management UI"
    "org.opencontainers.image.version"     = "${VERSION}"
    "org.opencontainers.image.revision"    = "${COMMIT}"
  }
}

target "ui-dev" {
  inherits = ["_ui"]
  tags     = ["${UI_REGISTRY}:${TAG}"]
  output   = ["type=docker"]
}

target "ui-ci" {
  inherits  = ["_ui"]
  tags      = ["${UI_REGISTRY}:${TAG}-ci"]
  platforms = ["linux/amd64"]
}

// Tags come from docker/metadata-action in the release workflow
// (bake-target docker-metadata-action-ui); these are the local defaults.
target "docker-metadata-action-ui" {
  tags = [
    "${UI_REGISTRY}:${TAG}",
    "${UI_REGISTRY}:latest",
  ]
}

target "ui-release" {
  inherits = ["_ui", "docker-metadata-action-ui"]
  platforms = [
    "linux/amd64",
    "linux/arm64",
  ]
  output = ["type=registry"]
}

// Stub Renovate image for the e2e harness (IMPL-0001 task 4.6). Built
// locally and in the E2E CI job, imported into k3d, never pushed: it is
// in no group, so `bake`, `bake ci` and `bake release` never build it.
variable "STUB_IMAGE" {
  default = "ghcr.io/donaldgifford/boopd-stub-renovate:dev"
}

target "stub-renovate" {
  context    = "."
  dockerfile = "test/stub-renovate/Dockerfile"
  tags       = ["${STUB_IMAGE}"]
  output     = ["type=docker"]
}

// Stub GitHub image for the chart e2e (IMPL-0001 task 7.8): fakegithub
// over TLS. Like stub-renovate, built locally and in CI, never pushed.
variable "STUB_GITHUB_IMAGE" {
  default = "ghcr.io/donaldgifford/boopd-stub-github:dev"
}

target "stub-github" {
  context    = "."
  dockerfile = "test/stub-github/Dockerfile"
  tags       = ["${STUB_GITHUB_IMAGE}"]
  output     = ["type=docker"]
}

// The mock OIDC issuer for the store, API and UI e2e (IMPL-0005 14.1).
// Like the other stubs, built locally and in CI, never pushed. It runs
// @donaldgifford/ui-server's mock issuer, so it needs NPM_TOKEN as _ui does.
variable "STUB_OIDC_IMAGE" {
  default = "ghcr.io/donaldgifford/boopd-stub-oidc:dev"
}

target "stub-oidc" {
  context    = "."
  dockerfile = "test/stub-oidc/Dockerfile"
  secret     = ["id=NPM_TOKEN,env=NPM_TOKEN"]
  tags       = ["${STUB_OIDC_IMAGE}"]
  output     = ["type=docker"]
}

// The OTLP receiver for the tracing e2e (IMPL-0009 5.8): records the
// spans boopd and the Jobs export. Like the other stubs, never pushed.
variable "STUB_OTLP_IMAGE" {
  default = "ghcr.io/donaldgifford/boopd-stub-otlp:dev"
}

target "stub-otlp" {
  context    = "."
  dockerfile = "test/stub-otlp/Dockerfile"
  tags       = ["${STUB_OTLP_IMAGE}"]
  output     = ["type=docker"]
}

// The stub scanner for the scan e2e (IMPL-0007 1.11): replays recorded
// Syft, Grype and Trivy output. Like the other stubs, never pushed.
variable "STUB_SCANNER_IMAGE" {
  default = "ghcr.io/donaldgifford/boopd-stub-scanner:dev"
}

target "stub-scanner" {
  context    = "."
  dockerfile = "test/stub-scanner/Dockerfile"
  tags       = ["${STUB_SCANNER_IMAGE}"]
  output     = ["type=docker"]
}
