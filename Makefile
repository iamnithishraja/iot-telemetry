SHELL := /bin/bash
COMPOSE := docker compose
-include .env
export
API := http://localhost:$(or $(BACKEND_PORT),8081)
SIM := http://localhost:$(or $(SIM_CONTROL_PORT),8090)
ID ?= sensor-003

.PHONY: help init up up-local down reset logs ps test chaos chaos-off kill-sensor revive-sensor restart-backend explain smoke dev-db dev-backend dev-sim dev-web

help: ## Show targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

init: ## Create .env with a fresh, unique topic namespace
	@if [ -f .env ]; then echo ".env exists (TOPIC_NAMESPACE=$$(grep ^TOPIC_NAMESPACE .env | cut -d= -f2))"; else \
	  ns=$$(uuidgen 2>/dev/null || cat /proc/sys/kernel/random/uuid); ns=$$(echo $$ns | tr 'A-Z' 'a-z'); \
	  sed "s/^TOPIC_NAMESPACE=.*/TOPIC_NAMESPACE=$$ns/" .env.example > .env; \
	  echo "wrote .env with TOPIC_NAMESPACE=$$ns"; fi

up: init ## Build and start everything (public broker); waits until healthy
	$(COMPOSE) up -d --build --wait
	@echo; echo "Dashboard: http://localhost:$(or $(WEB_PORT),8080)   API: $(API)/api/devices   Metrics: $(API)/metrics"

up-local: init ## Same, with a local Mosquitto broker instead of the public one
	MQTT_URL=mqtt://mosquitto:1883 $(COMPOSE) --profile local-broker up -d --build --wait

down: ## Stop containers (data is kept)
	$(COMPOSE) --profile local-broker down

reset: ## Stop containers AND delete the database volume
	$(COMPOSE) --profile local-broker down --volumes

logs: ## Follow logs
	$(COMPOSE) logs -f --tail=50

ps: ## Service health
	$(COMPOSE) ps

test: ## Go tests (race detector) + frontend tests
	cd backend && go test -race ./...
	cd simulator && go test -race ./...
	cd web && npm test --silent

chaos: ## Simulator in chaos mode: bad, duplicate, late and spiky messages
	SIM_CHAOS=true $(COMPOSE) up -d simulator

chaos-off: ## Simulator back to normal
	SIM_CHAOS=false $(COMPOSE) up -d simulator

kill-sensor: ## Power-cut one sensor (Last Will fires): make kill-sensor ID=sensor-003
	@curl -fsS -X POST "$(SIM)/devices/$(ID)/power?state=off" && echo "$(ID) powered off; the broker publishes its Last Will"

revive-sensor: ## Power a sensor back on: make revive-sensor ID=sensor-003
	@curl -fsS -X POST "$(SIM)/devices/$(ID)/power?state=on" && echo "$(ID) powered on"

restart-backend: ## Zero-loss demo: stop the backend for 30 s, then start it again
	$(COMPOSE) stop backend
	@for i in $$(seq 30 -1 1); do printf "\rbackend down, broker is queuing... %2ss " $$i; sleep 1; done; echo
	$(COMPOSE) start backend
	@echo "backend started: the broker replays its queue and the chart gap fills"

explain: ## Query plan for the 1-hour chart query
	@$(COMPOSE) exec -T timescaledb psql -U $(or $(POSTGRES_USER),iot) -d $(or $(POSTGRES_DB),iot) -c \
	  "EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) SELECT ts, temperature_c, humidity_pct FROM telemetry WHERE device_id = 'sensor-001' AND ts >= now() - interval '1 hour' ORDER BY ts;"

smoke: ## End-to-end checks against the running stack
	./scripts/smoke.sh

dev-db: ## Start only the database (for running Go services on the host)
	$(COMPOSE) up -d --wait timescaledb

dev-backend: ## Run the backend on the host on :8081
	cd backend && DATABASE_URL="postgres://$(or $(POSTGRES_USER),iot):$(or $(POSTGRES_PASSWORD),iot)@localhost:$(or $(DB_PORT),55432)/$(or $(POSTGRES_DB),iot)?sslmode=disable" HTTP_ADDR=:8081 go run ./cmd/backend

dev-sim: ## Run the simulator on the host
	cd simulator && CONTROL_ADDR=:8090 go run ./cmd/simulator

dev-web: ## Vite dev server with hot reload (proxies /api to :8081)
	cd web && npm run dev
