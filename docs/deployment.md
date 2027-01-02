# Docker deployment

## Source checkout

```sh
docker compose up -d --build --wait
docker compose logs filebrowser
curl -fsS http://127.0.0.1:8080/health
```

The default project is `filebrowser-hy-rust`. The image runs as UID and GID 1000. Protect the first-boot logs containing the generated admin password. Change it at [localhost](http://127.0.0.1:8080). Use `docker compose down` to stop while retaining volumes. Removing volumes destroys their contents.

| Compose volume | Container path | Purpose |
| --- | --- | --- |
| rust_files | /srv | Shared user files |
| rust_database | /database | hy.json, locks and shared upload state |
| rust_config | /config | Preview cache and optional configuration |

The default port mapping listens on loopback. For an authenticated HTTPS gateway, preserve the public path prefix using `FB_BASE_URL`, forward upgrade requests for WebSockets and exclude the API from caching. If you change the internal port, adjust the Compose mapping to match `FB_PORT`. Set `FB_CONFIG=/config/settings.json` explicitly to load a reviewed configuration. Command line and environment overrides take precedence.

## Published images

For v1.0.0-hy, first download and verify the offline Docker archive from the [release](https://github.com/forthedreamhy/filebrowser/releases/tag/v1.0.0-hy). Run `docker load -i filebrowser-v1.0.0-hy-docker-amd64.tar` (replace `amd64` with `arm64` on ARM64).

Download `compose.ghcr.yaml` and `SHA256SUMS` from the desired Rust release. Verify the checksum and image tag. Then run `docker compose -f compose.ghcr.yaml up -d --wait`. Before the first Rust release, the repository example requires an explicit `HY_TAG`. Old Go releases use a different database format.

## Migrating a Go backup

Use the [offline migration procedure](installation.md#upgrading-from-go) or the following Linux container equivalent in a fresh checkout. Place only the stopped database backup in `./backup/filebrowser.db`. Prepare a separate `./staging/files` copy, and an empty `./staging/database` directory writable by UID 1000.

```sh
docker compose build
docker compose run --rm --no-deps -v "$PWD/backup:/backup:ro" \
  -v "$PWD/staging/database:/database" filebrowser migrate /backup/filebrowser.db
docker compose run --rm --no-deps -v "$PWD/staging/database:/database" filebrowser users ls
```

Review the imported configuration. In the Compose file, replace `rust_database:/database` and `rust_files:/srv` with `./staging/database:/database` and `./staging/files:/srv`. Mount whole directories so atomic replacements work. Add `command: ["serve", "--disableExec=true", "--followExternalSymlinks=false"]` to require the migrated database. Check mounts with `docker compose config` before starting. Keep the Go volumes offline and intact for rollback.

## Optional Redis on Linux

Set a private random hexadecimal `REDIS_PASSWORD` in the deployment environment. Start the optional Redis service with `docker compose -f compose.yaml -f compose.redis.yaml up -d --build --wait`. Use the same files and project name for subsequent Compose commands. All instances must share the database directory and file tree through identical paths, with working file locks. Redis stores upload metadata. Back up the database directory, Redis data and user files together with services stopped. See the [recovery notes](rust.zh-CN.md).
