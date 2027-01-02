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
    -o /out/migrate ./cmd/migrate \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/outbox-relay ./cmd/outbox-relay \
 && mkdir -p /out/var/private-kyc

# ---- Runtime stage ---------------------------------------------------------
# Distroless static image: no shell, no package manager, only CA certificates,
# tzdata, /etc/passwd and the nonroot user (UID/GID 65532). The API binary's
# `healthcheck` subcommand replaces wget for the container HEALTHCHECK.
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app
COPY --from=builder --chown=65532:65532 /out/api /app/api
COPY --from=builder --chown=65532:65532 /out/migrate /app/migrate
COPY --from=builder --chown=65532:65532 /out/outbox-relay /app/outbox-relay
COPY --from=builder --chown=65532:65532 /out/var /app/var

LABEL org.opencontainers.image.title="Nusantara Finance API" \
      org.opencontainers.image.description="Nusantara Finance API, migration job, and Kafka outbox relay (distroless)" \
      org.opencontainers.image.vendor="Nusantara Finance"

USER 65532:65532
# 8080: HTTP API + /metrics + /health/*; 9090: optional gRPC health/reflection
# (GRPC_ENABLED=true). pprof (PPROF_*) stays on a private admin port.
EXPOSE 8080 9090

HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD ["/app/api", "healthcheck"]

ENTRYPOINT ["/app/api"]
