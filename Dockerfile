# syntax=docker/dockerfile:1
# 9FlowGo in a container. DOCKER.md tells how to run it.
#
# The dashboard and the program are built on the computer's own architecture;
# only the last stage is made for the one asked for.

FROM --platform=$BUILDPLATFORM node:22.24.0-trixie-slim AS dashboard
WORKDIR /src/web-ui
COPY web-ui/package.json web-ui/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY web-ui ./
# next.config.mjs builds the news about this version into the dashboard.
COPY CHANGELOG.md /src/
ENV NEXT_TELEMETRY_DISABLED=1
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS program
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
COPY --from=dashboard /src/web-ui/out/ internal/adapter/inbound/http/webui/
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build \
    version=$(sed -n 's/^  "version": "\(.*\)",$/\1/p' web-ui/package.json) && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$version" -o /9flow-go ./cmd/9flow-go

FROM alpine:3.24
LABEL org.opencontainers.image.title="9FlowGo" \
      org.opencontainers.image.description="High Performance AI Routing Infrastructure" \
      org.opencontainers.image.source="https://github.com/keyzerra/9FlowGo" \
      org.opencontainers.image.licenses="MIT"

# ffmpeg converts audio, procps has the ps that finds a leftover tunnel, su-exec
# gives up root, and tini ends what the Terminal page leaves behind.
RUN apk add --no-cache ca-certificates ffmpeg procps-ng su-exec tini tzdata && \
    addgroup -g 1000 flowgo && \
    adduser -D -H -u 1000 -G flowgo -h /app/data/home flowgo && \
    mkdir -p /app/data/home && chown -R flowgo:flowgo /app/data

COPY --from=program /9flow-go /app/9flow-go
COPY --chmod=755 docker/9flow-go.sh /usr/local/bin/9flow-go
COPY --chmod=755 docker/entrypoint.sh /entrypoint.sh
COPY LICENSE LICENSE-9ROUTER NOTICE /app/

# A container is updated with a new image, so 9FlowGo only tells that there is
# one: a check address without UPDATE_MANIFEST_URL turns installing it off.
ENV DATA_DIR=/app/data \
    HOSTNAME=0.0.0.0 \
    PORT=20128 \
    UPDATE_CHECK_URL=https://github.com/keyzerra/9FlowGo/releases/latest/download/update.json

WORKDIR /app/data
VOLUME /app/data
EXPOSE 20128
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --start-interval=1s \
  CMD wget -q -O /dev/null "http://127.0.0.1:${PORT}/api/health" || exit 1

ENTRYPOINT ["/sbin/tini", "--", "/entrypoint.sh"]
CMD ["serve"]
