#!/usr/bin/env bash
# Check that release.yml's SLSA jobs name the image and chart the
# release pushes. Reusable-workflow inputs cannot read env, so the
# references are spelled out and can drift from IMAGE_REPO,
# CHART_NAMESPACE and CHART_NAME (issue #8).
set -euo pipefail

workflow=".github/workflows/release.yml"
chart="charts/boopd/Chart.yaml"
# shellcheck disable=SC2016 # the literal GitHub expression, not a shell one
owner='${{ github.repository_owner }}'

env_value() {
  yq -r ".env.$1" "${workflow}"
}

registry="$(env_value REGISTRY)"
image_repo="$(env_value IMAGE_REPO)"
ui_image_repo="$(env_value UI_IMAGE_REPO)"
scan_image_repo="$(env_value SCAN_IMAGE_REPO)"
trivy_image_repo="$(env_value TRIVY_IMAGE_REPO)"
chart_namespace="$(env_value CHART_NAMESPACE)"
chart_name="$(env_value CHART_NAME)"

check() {
  local job="$1" want="$2" got
  got="$(yq -r ".jobs.\"${job}\".with.image" "${workflow}")"
  if [[ "${got}" != "${want}" ]]; then
    echo "${workflow}: jobs.${job}.with.image is ${got}, want ${want}" >&2
    return 1
  fi
}

status=0
check image-slsa "${registry}/${image_repo}" || status=1
check image-ui-slsa "${registry}/${ui_image_repo}" || status=1
check image-scan-slsa "${registry}/${scan_image_repo}" || status=1
check image-trivy-slsa "${registry}/${trivy_image_repo}" || status=1
check chart-slsa "${registry}/${chart_namespace}/${chart_name}" || status=1

if [[ "$(yq -r .name "${chart}")" != "${chart_name}" ]]; then
  echo "${chart}: name is not CHART_NAME (${chart_name})" >&2
  status=1
fi

# Every image reference must start with the owner expression, not a
# literal.
for repo in "${image_repo}" "${ui_image_repo}" "${scan_image_repo}" "${trivy_image_repo}"; do
  case "${repo}" in
    "${owner}"/*) ;;
    *) echo "${workflow}: ${repo} does not start with ${owner}" >&2; status=1 ;;
  esac
done

# The chart's security image defaults name what the release pushes.
values="charts/boopd/values.yaml"
scan_default="$(yq -r .security.image.repository "${values}")"
trivy_default="$(yq -r .security.trivyImage "${values}")"
if [[ "${scan_default##*/}" != "${scan_image_repo##*/}" ]]; then
  echo "${values}: security.image.repository is ${scan_default}, release pushes ${scan_image_repo##*/}" >&2
  status=1
fi
if [[ "${trivy_default##*/}" != "${trivy_image_repo##*/}" ]]; then
  echo "${values}: security.trivyImage is ${trivy_default}, release pushes ${trivy_image_repo##*/}" >&2
  status=1
fi

exit "${status}"
