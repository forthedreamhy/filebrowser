#!/usr/bin/env bash
# Use the tested native executable in both CI and release builds.
set -euo pipefail
ref=${1:-filebrowser-hy:ci}
tag=${2:-$(target/release/filebrowser-hy version | awk '{print $NF}')}
revision=${3:-$(git rev-parse HEAD)}
context=$(mktemp -d)
trap 'if [[ -n "${id:-}" ]]; then docker rm -fv "$id" >/dev/null; fi; rm -rf "$context"' EXIT
mkdir -p "$context"/{frontend,docker}
cp Dockerfile LICENSE target/release/filebrowser-hy "$context/"
cp docker/entrypoint.sh "$context/docker/"
cp -r frontend/dist "$context/frontend/"
docker build --pull --build-arg SOURCE=prebuilt -t "$ref" \
  --label "org.opencontainers.image.source=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY" \
  --label "org.opencontainers.image.revision=$revision" \
  --label "org.opencontainers.image.version=$tag" "$context"
version=$(docker run --rm --log-driver=none "$ref" version)
[[ "$version" == "File Browser HY Rust $tag" ]]

# Keep bootstrap credentials out of the logs and destroy the disposable volumes.
id=$(docker run -d --log-driver=none -e FB_CACHE_DIR=/config/previews -p 127.0.0.1::8080 "$ref")
url="http://$(docker port "$id" 8080/tcp)"
curl -fsS --retry 10 --retry-all-errors --retry-delay 1 "$url/health" | jq -e '.status == "OK"'
page=$(curl -fsS "$url/")
grep -Fq 'id="app"' <<< "$page"
entry=$(sed -n 's/.*src="\(\/static\/assets\/index-[^"]*\.js\)".*/\1/p' <<< "$page" | head -n 1)
test -n "$entry"
curl -fsS "$url$entry" -o "$context/entry.js"
cmp "$context/entry.js" "frontend/dist/${entry#/static/}"
[[ "$(docker inspect --format '{{.State.Health.Status}}' "$id")" == healthy ]] ||
  timeout 45 bash -c 'until [[ $(docker inspect --format "{{.State.Health.Status}}" "$1") == healthy ]]; do sleep 2; done' _ "$id"
