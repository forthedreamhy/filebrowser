# syntax=docker/dockerfile:1
ARG SOURCE=compiled

FROM node:24-bookworm-slim AS web
WORKDIR /web
COPY frontend/ ./
RUN npm install -g pnpm@10.33.4 && pnpm install --frozen-lockfile && pnpm run build

FROM rust:1-bookworm AS compiled
WORKDIR /build
COPY Cargo.toml Cargo.lock ./
COPY src/ src/
RUN cargo build --locked --release && install -Dm755 target/release/filebrowser-hy /out/filebrowser-hy
COPY --from=web /web/dist /out/frontend/dist

# The release job supplies the exact binary and Vue files tested on this architecture.
FROM scratch AS prebuilt
COPY filebrowser-hy /out/filebrowser-hy
COPY frontend/dist /out/frontend/dist

FROM ${SOURCE} AS artifacts
FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl tini \
    && rm -rf /var/lib/apt/lists/* && mkdir -p /srv /database /config && chown 1000:1000 /srv /database /config
WORKDIR /app
COPY --from=artifacts /out/ ./
COPY LICENSE ./
COPY --chmod=755 docker/entrypoint.sh /entrypoint.sh
ENV FB_DATABASE=/database/hy.json FB_ROOT=/srv FB_ADDRESS=0.0.0.0 FB_PORT=8080 FB_CACHE_DIR=/config/previews
USER 1000:1000
VOLUME ["/srv", "/database", "/config"]
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=4s --start-period=10s --retries=3 \
  CMD curl -fsS "http://127.0.0.1:${FB_PORT}${FB_BASE_URL%/}/health" || exit 1
ENTRYPOINT ["/usr/bin/tini", "--", "/entrypoint.sh"]
