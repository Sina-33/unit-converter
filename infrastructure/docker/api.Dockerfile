# AgentOS control plane (Go).
#
# Two stages: a build stage with the toolchain, and a distroless-style runtime
# that carries the binaries and nothing else. The final image has no shell and
# no package manager, so a compromised process has very little to work with.
#
# Build context is the repository root, because the migrations the migrate
# binary applies live at the root and are the single source of schema truth.

# ------------------------------------------------------------------ build
FROM golang:1.25-bookworm AS build

WORKDIR /src/services/api

# Dependencies are layered separately so a source-only change does not
# re-download the module graph.
COPY services/api/go.mod services/api/go.sum ./
RUN go mod download

COPY services/api/ ./

# CGO off for a static binary that runs on the distroless base. Symbol table
# and DWARF stripped: they are several megabytes of no operational value.
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
      -trimpath \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/agentos-api ./cmd/api \
 && CGO_ENABLED=0 GOOS=linux go build \
      -trimpath -ldflags="-s -w" \
      -o /out/agentos-migrate ./cmd/migrate \
 && CGO_ENABLED=0 GOOS=linux go build \
      -trimpath -ldflags="-s -w" \
      -o /out/agentos-seed ./cmd/seed

# ---------------------------------------------------------------- runtime
FROM gcr.io/distroless/static-debian12:nonroot AS runtime

# CA certificates come from the distroless base, which the runtime needs to
# reach an HTTPS object store or model provider.
COPY --from=build /out/agentos-api /usr/local/bin/agentos-api
COPY --from=build /out/agentos-migrate /usr/local/bin/agentos-migrate
COPY --from=build /out/agentos-seed /usr/local/bin/agentos-seed
COPY migrations /app/migrations
COPY data /app/data

ENV AGENTOS_MIGRATIONS_DIR=/app/migrations \
    AGENTOS_SEED_DIR=/app/data/northstar \
    AGENTOS_HTTP_ADDR=:8080

USER nonroot:nonroot
EXPOSE 8080

# The binary probes itself, so the image needs no shell or curl.
HEALTHCHECK --interval=15s --timeout=5s --start-period=20s --retries=5     CMD ["/usr/local/bin/agentos-api", "healthcheck"]

ENTRYPOINT ["/usr/local/bin/agentos-api"]
