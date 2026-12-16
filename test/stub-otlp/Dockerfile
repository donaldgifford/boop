# syntax=docker/dockerfile:1.7
# Stub OTLP receiver for the tracing e2e only (IMPL-0009 task 5.8). Never published.
FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.* ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY test/stub-otlp/ test/stub-otlp/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/stub-otlp ./test/stub-otlp

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/stub-otlp /usr/local/bin/stub-otlp
ENTRYPOINT ["/usr/local/bin/stub-otlp"]
