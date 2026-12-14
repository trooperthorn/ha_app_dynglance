ARG BUILD_FROM=ghcr.io/home-assistant/base:3.24@sha256:93ef607824e3f27e868f11b10938283a98bf880ed57bcf8eaa81c6c2d521f6f5
ARG NUGLANCE_REPO=https://github.com/trooperthorn/ha_app_nuglance.git
ARG NUGLANCE_REF=main

FROM --platform=$BUILDPLATFORM golang:1.26.11-alpine3.24 AS builder

ARG NUGLANCE_REPO
ARG NUGLANCE_REF
ARG TARGETARCH
# Keep in sync with the `version:` field in config.yaml.
ARG TARGETVARIANT
ARG APP_VERSION="2026.12.13.19"

RUN apk add --no-cache git

WORKDIR /src
RUN git clone --depth 1 --branch "${NUGLANCE_REF}" "${NUGLANCE_REPO}" .

RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} GOARM=${TARGETVARIANT#v} \
    go build -trimpath \
    -ldflags="-s -w -X github.com/trooperthorn/ha_app_nuglance/internal/nuglance.buildVersion=${APP_VERSION}" \
    -o /nuglance .

FROM ${BUILD_FROM}

# tzdata: honor the "timezone" add-on option; curl: used by run.sh/HEALTHCHECK.
RUN apk add --no-cache tzdata curl

WORKDIR /app
COPY --from=builder /nuglance /usr/bin/nuglance
COPY run.sh /run.sh
COPY starter /usr/share/nuglance/starter
RUN chmod a+x /run.sh /usr/bin/nuglance

EXPOSE 8080/tcp

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/ -o /dev/null || exit 1

CMD [ "/run.sh" ]
