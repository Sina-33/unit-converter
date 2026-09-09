#!/usr/bin/env bash
# AgentOS bootstrap: get a fresh checkout to a running stack with one command.
#
#   ./scripts/bootstrap.sh          # build, start, seed the demo data
#   ./scripts/bootstrap.sh --no-seed
#
# Idempotent: safe to re-run. Never overwrites an existing .env.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

log() { printf '\033[1;34m[bootstrap]\033[0m %s\n' "$1"; }
fail() { printf '\033[1;31m[bootstrap]\033[0m %s\n' "$1" >&2; exit 1; }

command -v docker >/dev/null 2>&1 || fail "Docker is required: https://docs.docker.com/engine/install/"
docker compose version >/dev/null 2>&1 || fail "Docker Compose v2 is required (bundled with recent Docker)."

if [ ! -f .env ]; then
  log "Creating .env from .env.example"
  cp .env.example .env
  rand() { openssl rand -base64 48 2>/dev/null | tr -dc 'A-Za-z0-9' | head -c 64 || head -c 64 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 64; }
  sed -i.bak \
    -e "s/^AGENTOS_JWT_SECRET=$/AGENTOS_JWT_SECRET=$(rand)/" \
    -e "s/^AGENTOS_AGENT_SHARED_KEY=$/AGENTOS_AGENT_SHARED_KEY=$(rand)/" \
    -e "s/^POSTGRES_PASSWORD=$/POSTGRES_PASSWORD=$(rand)/" \
    -e "s/^AGENTOS_S3_ACCESS_KEY=$/AGENTOS_S3_ACCESS_KEY=agentos$(rand | head -c 12)/" \
    -e "s/^AGENTOS_S3_SECRET_KEY=$/AGENTOS_S3_SECRET_KEY=$(rand)/" \
    .env && rm -f .env.bak
  log "Generated random secrets in .env (non-secret defaults left as-is)."
  log "Set AGENTOS_LLM_API_KEY in .env for missions to run against a real model."
else
  log ".env already exists, leaving it untouched."
fi

log "Building and starting the stack (this can take a few minutes on first run)..."
docker compose up -d --build

log "Waiting for the API to become healthy..."
for _ in $(seq 1 60); do
  status="$(docker compose ps --format '{{.Name}} {{.Health}}' 2>/dev/null | awk '$1 ~ /-api-/ {print $2}')"
  [ "$status" = "healthy" ] && break
  sleep 3
done
[ "$status" = "healthy" ] || log "API health is still settling; check 'make logs' if this persists."

if [ "${1:-}" != "--no-seed" ]; then
  log "Seeding the Northstar Technologies demo workspace..."
  PORT="$(grep -m1 '^AGENTOS_PORT=' .env | cut -d= -f2)"
  python3 scripts/seed.py --api-url "http://localhost:${PORT:-3333}" || \
    log "Seeding failed or is incomplete — the stack is still usable; re-run 'make seed' later."
fi

PORT="$(grep -m1 '^AGENTOS_PORT=' .env | cut -d= -f2)"
log "Done. Open http://localhost:${PORT:-3333}"
