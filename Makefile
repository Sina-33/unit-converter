.PHONY: bootstrap up down restart logs health seed ps build test lint

bootstrap:
	./scripts/bootstrap.sh

up:
	docker compose up -d --build

down:
	docker compose down

restart:
	docker compose restart

logs:
	docker compose logs -f --tail=200

ps:
	docker compose ps

build:
	docker compose build

health:
	docker compose ps
	@curl -fsS http://localhost:$${AGENTOS_PORT:-3333}/healthz && echo " gateway ok"

seed:
	python3 scripts/seed.py --api-url http://localhost:$${AGENTOS_PORT:-3333}

test:
	cd services/api && go test -race ./...
	cd services/agent && python3 -m pytest -q
	cd apps/web && npm test -- --run

lint:
	cd services/api && gofmt -l . && go vet ./...
	cd services/agent && ruff check .
	cd apps/web && npm run lint
