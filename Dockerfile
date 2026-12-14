FROM golang:1.26.12-alpine3.24 AS builder

WORKDIR /app

ARG APP_VERSION=

# Copy dependency files first (better layer caching)
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

# Copy source code
COPY . .

# Build with cache
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o nuglance \
    -ldflags="-X github.com/trooperthorn/ha_app_nuglance/internal/nuglance.buildVersion=${APP_VERSION}" .

FROM alpine:3.24

# zfs: lets gopsutil's disk-usage lookups shell out to `zfs` for accurate
# used/available stats on ZFS-backed mounts (server-stats widget).
# curl: used by the HEALTHCHECK below.
# apk upgrade first: patches base-image packages (libssl, busybox, etc.) to
# whatever Alpine's repo currently has, not just what was baked into this
# image tag's layer when it was last published; see docs/decisions.md.
RUN apk upgrade --no-cache && apk add --no-cache zfs curl

WORKDIR /app
COPY --from=builder /app/nuglance .
RUN mkdir -p /app/config

EXPOSE 8080/tcp
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/ -o /dev/null || exit 1
ENTRYPOINT ["/app/nuglance", "--config", "/app/config/nuglance.yml"]
