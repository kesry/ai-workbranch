# syntax=docker/dockerfile:1

ARG VERSION=dev

FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
    -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/gateway ./cmd/gateway

FROM python:3.11-slim-bookworm

ENV TZ=Asia/Shanghai \
    PYTHONUNBUFFERED=1 \
    GATEWAY_DATA_DIR=/data \
    GATEWAY_LISTEN=127.0.0.1:8080 \
    GATEWAY_WEBUI_LISTEN=127.0.0.1:8081

RUN apt-get update \
 && apt-get install -y --no-install-recommends nginx tzdata ca-certificates curl \
 && rm -rf /var/lib/apt/lists/* \
 && ln -snf /usr/share/zoneinfo/Asia/Shanghai /etc/localtime \
 && echo "Asia/Shanghai" > /etc/timezone \
 && pip install --no-cache-dir PyYAML==6.0.3

WORKDIR /app
COPY --from=build /out/gateway /usr/local/bin/gateway
COPY nginx/nginx.conf /etc/nginx/nginx.conf
COPY docker/entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh && mkdir -p /data

VOLUME ["/data"]
EXPOSE 48987 48988

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD curl -fsS http://127.0.0.1:48987/healthz >/dev/null || exit 1

ENTRYPOINT ["/entrypoint.sh"]
