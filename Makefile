# adnek developer tasks. POSIX sh recipes (Linux, macOS, Git Bash on Windows). `make` lists targets.
.DEFAULT_GOAL := help

# Local overrides (see .env.example). Values must not contain '#' or spaces.
-include .env
# Development databases of `make deps-up` unless .env sets them (the server itself has no built-in credentials).
ADNEK_POSTGRES_URL ?= postgres://adnek:adnek@localhost:5432/adnek?sslmode=disable
ADNEK_CLICKHOUSE_URL ?= clickhouse://adnek:adnek@localhost:9000/adnek
export

GO       ?= go
# Release builds use the tag without "v" (0.0.1), like the image and the chart.
VERSION  ?= $(patsubst v%,%,$(shell git describe --tags --always --dirty 2>/dev/null || echo dev))
IMAGE    ?= ghcr.io/adnek-com/adnek
EXE      := $(shell $(GO) env GOEXE)
LDFLAGS  := -s -w -X main.version=$(VERSION)
COMPOSE_DEV := docker compose -f deploy/compose/docker-compose.dev.yml
# Same golangci-lint version as CI (.github/workflows/ci.yml); bump both together.
GOLANGCI ?= $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
HELM     ?= $(if $(shell command -v helm 2>/dev/null),helm,$(GO) run helm.sh/helm/v3/cmd/helm@latest)
TIMEZONE ?= UTC
CURRENCY ?= EUR
GEOIP_DIR ?= data/geoip

# Tests run without the ADNEK_* variables that .env exports (a dev ADNEK_GEOIP_PATH or ADNEK_SECRET_KEY would
# change what the tests see).
NO_ADNEK_ENV = env $$(env | sed -n 's/^\(ADNEK_[A-Z0-9_]*\)=.*/-u \1/p')

.PHONY: help deps-up deps-down dev dev-api dev-web build-web build-tracker build test test-integration \
	lint generate licenses migrate bootstrap geoip bots fx docker helm-lint clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' Makefile

deps-up: ## Start Postgres, ClickHouse, Valkey (dev compose) and wait until healthy
	$(COMPOSE_DEV) up -d --wait

deps-down: ## Stop dev dependencies (data volumes are kept; add -v manually to wipe)
	$(COMPOSE_DEV) down

dev: deps-up ## Start deps, then explain how to run API + UI
	@echo "Run in two terminals:"
	@echo "  make dev-api   # Go server on :8080 (all roles, migrations on start)"
	@echo "  make dev-web   # Vite on :5173, proxies /api, /mcp, /adnek.js to :8080"
	@echo "First time: make bootstrap ORG=Acme SITE=Web DOMAIN=localhost"

dev-api: ## Run the Go server with text logs
	ADNEK_LOG_FORMAT=text $(GO) run ./cmd/adnek serve

dev-web: ## Run the Vite dev server
	pnpm --filter @adnek/web dev

build-web: ## Build the web UI into web/dist (embedded)
	pnpm --filter @adnek/web build

build-tracker: ## Build the tracker into tracker/dist (embedded)
	pnpm --filter @adnek/tracker build

build: build-web build-tracker ## Build bin/adnek with embedded UI and tracker
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/adnek$(EXE) ./cmd/adnek

test: ## Unit tests (Go + web + tracker)
	$(NO_ADNEK_ENV) $(GO) test ./...
	pnpm -r test

# Windows: without DOCKER_HOST, testcontainers probes the Docker pipe with os.Stat; with many test binaries at once
# the pipe is busy, the probe falls through to "rootless Docker is not supported on Windows" and that error is
# cached for the whole package. An explicit npipe host skips the probe (the client retries busy pipes).
ifeq ($(shell $(GO) env GOOS),windows)
test-integration: export DOCKER_HOST ?= npipe:////./pipe/docker_engine
endif
test-integration: build-web build-tracker ## Integration tests against real databases (needs Docker; serves the built UI and tracker)
	$(NO_ADNEK_ENV) $(GO) test -tags=integration ./...

lint: ## golangci-lint + biome
	$(GOLANGCI) run
	pnpm exec biome check .

generate: ## Regenerate sqlc code, api/openapi.json and web API types
	$(GO) generate ./...
	$(GO) run ./cmd/adnek openapi --out api/openapi.json
	pnpm --filter @adnek/web gen:api

licenses: ## Regenerate web/public/third-party-licenses.txt (Go modules + web packages; needs go, pnpm install)
	node web/scripts/third-party-licenses.mjs

migrate: ## Apply Postgres + ClickHouse migrations
	$(GO) run ./cmd/adnek migrate

bootstrap: ## Create org, site and admin token: make bootstrap ORG=.. SITE=.. DOMAIN=.. [TIMEZONE=Europe/Berlin] [CURRENCY=EUR]
	@if [ -z "$(ORG)" ] || [ -z "$(SITE)" ] || [ -z "$(DOMAIN)" ]; then \
		echo "usage: make bootstrap ORG=Acme SITE=Web DOMAIN=example.com [TIMEZONE=UTC] [CURRENCY=EUR]"; exit 1; fi
	$(GO) run ./cmd/adnek bootstrap --org "$(ORG)" --site "$(SITE)" --domain "$(DOMAIN)" --timezone "$(TIMEZONE)" --currency "$(CURRENCY)"

# DB-IP publishes the Lite database monthly; early in a month the new file may not exist yet, so fall back
# to the previous month. GNU date (Linux, Git Bash) first, BSD date (macOS) second.
geoip: ## Download the free DB-IP City Lite geo database (CC BY 4.0) to data/geoip/dbip-city-lite.mmdb
	@mkdir -p $(GEOIP_DIR)
	@set -e; cur=$$(date -u +%Y-%m); \
	prev=$$(date -u -d "$$cur-01 -1 month" +%Y-%m 2>/dev/null || date -u -v-1m +%Y-%m); \
	for m in $$cur $$prev; do \
		url="https://download.db-ip.com/free/dbip-city-lite-$$m.mmdb.gz"; \
		echo "fetching $$url"; \
		if curl -fsSL --retry 2 -o "$(GEOIP_DIR)/dbip-city-lite.mmdb.gz" "$$url"; then \
			gunzip -f "$(GEOIP_DIR)/dbip-city-lite.mmdb.gz"; \
			echo "wrote $(GEOIP_DIR)/dbip-city-lite.mmdb; set ADNEK_GEOIP_PATH=./$(GEOIP_DIR)/dbip-city-lite.mmdb"; \
			echo "DB-IP Lite is CC BY 4.0: credit 'IP Geolocation by DB-IP (https://db-ip.com)' where geo data is shown."; \
			exit 0; \
		fi; \
	done; \
	echo "geoip: download failed" >&2; exit 1

# Before a release: refresh the embedded bot list (MIT), then update the commit in internal/bots/bots.go, run
# go test ./internal/bots/ (the browser fixtures must still pass) and make licenses.
BOTS_URL = https://raw.githubusercontent.com/monperrus/crawler-user-agents/master
bots: ## Update the embedded bot list internal/bots/data (crawler-user-agents, MIT)
	curl -fsSL --retry 2 -o internal/bots/data/crawler-user-agents.json $(BOTS_URL)/crawler-user-agents.json
	curl -fsSL --retry 2 -o internal/bots/data/LICENSE $(BOTS_URL)/LICENSE
	$(GO) test ./internal/bots/

# Before a release: refresh the embedded ECB exchange rates (the fallback when the worker cannot download them).
fx: ## Update the embedded ECB reference rates internal/fx/data (last 90 days)
	curl -fsSL --retry 2 -o internal/fx/data/eurofxref-hist-90d.xml https://www.ecb.europa.eu/stats/eurofxref/eurofxref-hist-90d.xml
	$(GO) test ./internal/fx/

docker: ## Build the container image (IMAGE, VERSION overridable)
	docker build --pull --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

helm-lint: ## Lint and render the Helm chart with every ci/ and examples/ values file, plus the guards that must fail (uses `go run` if helm is not installed)
	set -e; for f in deploy/helm/adnek/ci/*-values.yaml; do \
	  $(HELM) lint deploy/helm/adnek --strict -f $$f; \
	  $(HELM) template adnek deploy/helm/adnek -f $$f --kube-version 1.30.0 > /dev/null; \
	done
	@# The examples keep example.com for the reader to replace, which the chart refuses unless allowed.
	set -e; for f in deploy/helm/adnek/examples/*-values.yaml; do \
	  $(HELM) lint deploy/helm/adnek --strict -f $$f --set allowExampleHosts=true; \
	  $(HELM) template adnek deploy/helm/adnek -f $$f --set allowExampleHosts=true --kube-version 1.30.0 > /dev/null; \
	done
	@# The GitOps combination (mode all, existingSecret, no NetworkPolicy) renders no Secret, also from a vendored copy
	@# without templates/secret.yaml (the only template with a Secret); image.digest pins the image.
	set -e; t="$(HELM) template adnek deploy/helm/adnek --kube-version 1.30.0"; \
	  ! $$t -f deploy/helm/adnek/ci/gitops-values.yaml | grep -q 'kind: Secret' || exit 1; \
	  test "$$(grep -l 'kind: Secret' deploy/helm/adnek/templates/*)" = deploy/helm/adnek/templates/secret.yaml; \
	  v="$$(mktemp -d)"; cp -r deploy/helm/adnek "$$v"; rm "$$v/adnek/templates/secret.yaml"; \
	  $(HELM) template adnek "$$v/adnek" -f deploy/helm/adnek/ci/gitops-values.yaml --kube-version 1.30.0 > /dev/null; rm -rf "$$v"; \
	  $$t -f deploy/helm/adnek/ci/gitops-values.yaml | grep -q 'image: ghcr.io/adnek-com/adnek:develop-0000000@sha256:0000'; \
	  $$t -f deploy/helm/adnek/ci/medium-values.yaml --set secrets.secretKey= --set secrets.allowMissingSecretKey=true > /dev/null
	@# migrations.hook: argocd (gitops) renders a Sync hook and no Helm hook, none a plain Job named by its spec hash;
	@# egress (medium) gives every component and the migration Job (a Helm hook before the Job) Egress rules; the GeoIP
	@# download adds ADNEK_GEOIP_URL (gitops: the all pod; medium: the worker only), no init container; the gitops
	@# serviceAccount and init containers render in the Deployment and the Job, the init containers restricted-ready.
	set -e; t="$(HELM) template adnek deploy/helm/adnek --kube-version 1.30.0"; \
	  g="$$($$t -f deploy/helm/adnek/ci/gitops-values.yaml)"; \
	  echo "$$g" | grep -q 'argocd.argoproj.io/hook: Sync'; \
	  ! echo "$$g" | grep -q 'helm.sh/hook' || exit 1; \
	  echo "$$g" | grep -q 'name: ADNEK_GEOIP_URL'; \
	  ! echo "$$g" | grep -q 'name: geoip$$' || exit 1; \
	  test "$$(echo "$$g" | grep -c 'serviceAccountName: adnek$$')" = 2; \
	  test "$$(echo "$$g" | grep -c 'automountServiceAccountToken: false')" = 2; \
	  test "$$(echo "$$g" | grep -A12 'initContainers:' | grep -c 'allowPrivilegeEscalation: false')" = 2; \
	  n="$$($$t -f deploy/helm/adnek/ci/medium-values.yaml --set migrations.hook=none)"; \
	  echo "$$n" | grep -Eq 'name: adnek-migrate-[0-9a-f]{8}$$'; \
	  ! echo "$$n" | grep -Eq 'helm.sh/hook|argocd.argoproj.io/hook' || exit 1; \
	  m="$$($$t -f deploy/helm/adnek/ci/medium-values.yaml)"; \
	  test "$$(echo "$$m" | grep -c 'policyTypes: \[Ingress, Egress\]')" = 4; \
	  echo "$$m" | grep -q 'helm.sh/hook-weight: "-5"'; \
	  test "$$(echo "$$m" | grep -c 'name: ADNEK_GEOIP_URL')" = 1
	@# Guards: several pods with in-memory sessions or an embedded queue, a ServiceMonitor the NetworkPolicy would block,
	@# a missing secret key, example hosts, credentials in the ConfigMap, create=false without existingSecret and invalid
	@# values must not render.
	set -e; t="$(HELM) template adnek deploy/helm/adnek --kube-version 1.30.0 -f deploy/helm/adnek/ci/medium-values.yaml"; \
	  $$t > /dev/null; \
	  ! $$t --set secrets.secretKey= > /dev/null 2>&1 || exit 1; \
	  ! $$t --set allowExampleHosts=false > /dev/null 2>&1 || exit 1; \
	  ! $$t --set config.ADNEK_SECRET_KEY=x > /dev/null 2>&1 || exit 1; \
	  ! $$t --set config.ADNEK_SMTP_PASSWORD=x > /dev/null 2>&1 || exit 1; \
	  ! $$t --set config.ADNEK_POSTGRES_URL=x > /dev/null 2>&1 || exit 1; \
	  ! $$t --set config.ADNEK_RECORDINGS_S3_SECRET_KEY=x > /dev/null 2>&1 || exit 1; \
	  ! $$t --set secrets.create=false > /dev/null 2>&1 || exit 1; \
	  ! $$t --set image.digest=sha256:abc > /dev/null 2>&1 || exit 1; \
	  ! $$t --set secrets.valkeyURL= > /dev/null 2>&1 || exit 1; \
	  ! $$t --set secrets.natsURL= > /dev/null 2>&1 || exit 1; \
	  ! $$t --set mode=all --set all.replicas=2 > /dev/null 2>&1 || exit 1; \
	  ! $$t --set mode=both > /dev/null 2>&1 || exit 1; \
	  ! $$t --set-json 'networkPolicy.metricsFrom=[]' > /dev/null 2>&1 || exit 1; \
	  ! $$t --set migrations.hook=flux > /dev/null 2>&1 || exit 1; \
	  ! $$t --set-json 'networkPolicy.egress.postgres.ports=[]' > /dev/null 2>&1 || exit 1; \
	  ! $$t --set geoip.download.url=ftp://x > /dev/null 2>&1 || exit 1; \
	  ! $$t --set-json 'components.worker.initContainers=[{"name":"x"}]' > /dev/null 2>&1 || exit 1; \
	  ! $$t --set serviceAccount.name=Adnek_SA > /dev/null 2>&1 || exit 1; \
	  echo "helm guards ok"

clean: ## Remove build output (keeps the embed placeholders)
	rm -rf bin web/dist tracker/dist
	mkdir -p web/dist tracker/dist
	touch web/dist/.gitkeep tracker/dist/.gitkeep
