SHELL := /bin/sh
.DEFAULT_GOAL := help

GO ?= go
DOCKER_COMPOSE ?= docker compose
ENV_FILE ?= .env

-include $(ENV_FILE)
export

VERSION ?= dev
COMMIT ?= unknown
BUILD_TIME ?= unknown

LDFLAGS := -s -w \
	-X github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo.Version=$(VERSION) \
	-X github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo.Commit=$(COMMIT) \
	-X github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo.BuildTime=$(BUILD_TIME)

# Derive integration-test URLs from the local .env values. Override either
# variable if your password contains URL-reserved characters.
TEST_DATABASE_URL ?= postgres://$(POSTGRES_USER):$(POSTGRES_PASSWORD)@127.0.0.1:$(POSTGRES_PORT)/nusantara_finance_test?sslmode=disable
TEST_REDIS_URL ?= redis://:$(REDIS_PASSWORD)@127.0.0.1:$(REDIS_PORT)/0

.PHONY: help env fmt fmt-check vet test test-race test-integration build run migrate-up migrate-down migrate-version dev-up dev-down dev-reset dev-logs smoke check

help: ## Show available targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

env: ## Create .env from .env.example when it does not exist
	@test -f $(ENV_FILE) || (cp .env.example $(ENV_FILE) && echo "Created $(ENV_FILE) from template; review local values.")

fmt: ## Format Go source
	$(GO) fmt ./...
	gofmt -w cmd internal migrations

fmt-check: ## Fail when Go files are not gofmt-clean
	@files="$$(gofmt -l .)"; if [ -n "$$files" ]; then echo "Files need gofmt:"; echo "$$files"; exit 1; fi

vet: ## Run go vet
	$(GO) vet ./...

test: ## Run unit tests (integration tests skip without TEST_* variables)
	$(GO) test -count=1 ./...

test-race: ## Run unit tests with the race detector
	$(GO) test -race -count=1 ./...

test-integration: env ## Start PostgreSQL/Redis and run all tests, including integration
	$(DOCKER_COMPOSE) up -d --wait postgres redis
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" TEST_REDIS_URL="$(TEST_REDIS_URL)" $(GO) test -race -count=1 -covermode=atomic -coverprofile=coverage.out ./...

build: ## Build api, migrate and outbox-relay binaries into bin/
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/api ./cmd/api
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o bin/migrate ./cmd/migrate
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/outbox-relay ./cmd/outbox-relay

run: ## Run the API on the host (requires .env values exported in your shell)
	$(GO) run ./cmd/api

migrate-up: env ## Apply migrations through the Compose migrate service
	$(DOCKER_COMPOSE) run --rm migrate up

migrate-down: env ## Roll back one migration (override STEPS=N if needed)
	$(DOCKER_COMPOSE) run --rm migrate down -steps $(or $(STEPS),1)

migrate-version: env ## Print the applied migration version
	$(DOCKER_COMPOSE) run --rm migrate version

dev-up: env ## Build and start the local stack, including migrations
	$(DOCKER_COMPOSE) up -d --build --wait

dev-down: ## Stop the local stack, keeping volumes
	$(DOCKER_COMPOSE) down

dev-reset: ## DESTRUCTIVE: stop the local stack and delete local database/Redis volumes
	$(DOCKER_COMPOSE) down -v

dev-logs: ## Follow local stack logs
	$(DOCKER_COMPOSE) logs -f --tail=100

smoke: ## Check the local API liveness and readiness endpoints with curl
	curl --fail --silent --show-error http://127.0.0.1:$(or $(API_PORT),18080)/health/live
	@echo
	curl --fail --silent --show-error http://127.0.0.1:$(or $(API_PORT),18080)/health/ready
	@echo

check: fmt-check vet test build ## Local pre-commit quality gate
