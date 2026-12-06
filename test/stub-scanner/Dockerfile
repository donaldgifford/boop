# syntax=docker/dockerfile:1.7
# Stub scanner image for e2e tests only (IMPL-0007 task 1.11): replays
# the recordings in internal/scan/testdata as Syft, Grype or Trivy.
# Never published.
FROM golang:1.27.4 AS build
WORKDIR /src
COPY go.* ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY test/stub-scanner/ test/stub-scanner/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/stub-scanner ./test/stub-scanner

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/stub-scanner /usr/local/bin/stub-scanner
# The commands boopd's runners name (internal/scan/{syft,grype,trivy}).
COPY --from=build /out/stub-scanner /syft
COPY --from=build /out/stub-scanner /grype
COPY --from=build /out/stub-scanner /usr/local/bin/trivy
COPY internal/scan/testdata/syft/ /fixtures/syft/
COPY internal/scan/testdata/grype/ /fixtures/grype/
COPY internal/scan/testdata/trivy/ /fixtures/trivy/
ENTRYPOINT ["/usr/local/bin/stub-scanner"]
