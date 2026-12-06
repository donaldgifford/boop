# boop-trivy (DESIGN-0007 § Databases and offline operation): Trivy with
# its misconfiguration checks bundle baked in, so the scan Job's trivy
# container runs with no network. Renovate bumps the base image (both
# FROM lines, with record.sh's pin, in one pull request); every build,
# each release included, fetches the current bundle.

# The bundle is the same for every platform, so it is fetched once on
# the build platform rather than under emulation for each target.
FROM --platform=$BUILDPLATFORM ghcr.io/aquasecurity/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36 AS bundle
# A misconfiguration scan of an empty directory downloads the checks
# bundle into the cache directory and nothing else.
RUN mkdir -p /tmp/empty \
  && trivy --cache-dir /opt/trivy fs --quiet --scanners misconfig \
    --cache-backend memory --skip-db-update /tmp/empty \
  && test -d /opt/trivy/policy/content \
  && chmod -R a+rX /opt/trivy

FROM ghcr.io/aquasecurity/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36
COPY --from=bundle /opt/trivy /opt/trivy
# Offline by default: the bundle above, no database, no update checks.
ENV TRIVY_CACHE_DIR=/opt/trivy \
    TRIVY_SKIP_CHECK_UPDATE=true \
    TRIVY_SKIP_DB_UPDATE=true \
    TRIVY_SKIP_VERSION_CHECK=true \
    TRIVY_DISABLE_TELEMETRY=true \
    TRIVY_OFFLINE_SCAN=true \
    TRIVY_CACHE_BACKEND=memory
USER 65532:65532
LABEL org.opencontainers.image.source="https://github.com/donaldgifford/boop" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.description="Trivy with its checks bundle, for boopd-scan"
