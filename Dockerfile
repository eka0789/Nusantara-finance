# syntax=docker/dockerfile:1

# ---- Build stage -----------------------------------------------------------
FROM golang:1.27.5-alpine AS builder

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w \
    -X github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo.Version=${VERSION} \
    -X github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo.Commit=${COMMIT} \
    -X github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo.BuildTime=${BUILD_TIME}" \
    -o /out/api ./cmd/api \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/migrate ./cmd/migrate

# ---- Runtime stage ---------------------------------------------------------
FROM alpine:3.23

RUN apk upgrade --no-cache \
 && apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 10001 app \
 && adduser -S -D -H -u 10001 -G app app \
 && mkdir -p /app \
 && chown -R 10001:10001 /app

WORKDIR /app
COPY --from=builder --chown=10001:10001 /out/api /app/api
COPY --from=builder --chown=10001:10001 /out/migrate /app/migrate

LABEL org.opencontainers.image.title="Nusantara Finance API" \
      org.opencontainers.image.description="Phase 1 backend foundation for Nusantara Finance" \
      org.opencontainers.image.vendor="Nusantara Finance"

USER 10001:10001
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/health/live || exit 1

ENTRYPOINT ["/app/api"]
