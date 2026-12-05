# syntax=docker/dockerfile:1.7
# Multi-stage build: small distroless image, cached module + build layers.

FROM golang:1.27.4 AS build
WORKDIR /src
COPY go.* ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build \
      -trimpath \
      -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
      -o /out/boopd ./cmd/boopd && \
    CGO_ENABLED=0 go build \
      -trimpath \
      -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
      -o /out/boopd-scan ./cmd/boopd-scan

# boopd-scan (ADR-0010, IMPL-0007 OQ11): its own image from the same
# build, selected with bake's target "boopd-scan". It holds no boopd
# binary, and the boopd image below holds no boopd-scan.
FROM gcr.io/distroless/static-debian12:nonroot AS boopd-scan
COPY --from=build /out/boopd-scan /usr/local/bin/boopd-scan
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/boopd-scan"]

# boopd, the default (last) stage.
FROM gcr.io/distroless/static-debian12:nonroot AS boopd
COPY --from=build /out/boopd /usr/local/bin/boopd
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/boopd"]
