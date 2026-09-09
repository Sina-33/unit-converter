# AgentOS web frontend.
#
# Built to static assets and served by nginx — never `npm run dev`. The dev
# server is a development tool with hot-reload machinery and unminified
# output; production serves the same static bundle every time, byte for byte.

# ------------------------------------------------------------------ build
FROM node:22-bookworm-slim AS build

WORKDIR /app

# package-lock.json first so a source-only change does not reinstall the
# dependency tree.
COPY apps/web/package.json apps/web/package-lock.json* ./
RUN npm ci --no-audit --no-fund

COPY apps/web/ ./
# The API is same-origin behind the gateway in every deployment, so the build
# needs no API base URL baked in.
RUN npm run build

# ---------------------------------------------------------------- runtime
FROM nginxinc/nginx-unprivileged:1.27-alpine AS runtime

COPY infrastructure/docker/nginx.web.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html

# nginx-unprivileged already runs as uid 101 and listens on 8080 by default;
# the config below pins that explicitly so it does not depend on the image's
# default staying the same across a base-image upgrade.
EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=5 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1

CMD ["nginx", "-g", "daemon off;"]
