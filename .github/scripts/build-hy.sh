#!/usr/bin/env bash
# Run on the target architecture after building frontend/dist.
set -euo pipefail
[[ "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" == "linux/$ARCH" ]]
context=$(mktemp -d)
out=dist/hy
mkdir -p "$out" "$context/docker"
cp Dockerfile "$context"
cp -r docker/common docker/alpine "$context/docker/"
cp LICENSE frontend/public/vendor/archive-NOTICES.txt "$context/"
export CGO_ENABLED=0
revision=${REVISION:0:8}
version=${TAG#v}
flags="-s -w -X github.com/filebrowser/filebrowser/v2/version.Version=${version^^} -X github.com/filebrowser/filebrowser/v2/version.CommitSHA=$revision"
go build -mod=readonly -trimpath -ldflags="$flags" -o "$context/filebrowser" .
tar -C "$context" -czf "$out/filebrowser-$TAG-linux-$ARCH.tar.gz" filebrowser LICENSE archive-NOTICES.txt

if [[ "$ARCH" == amd64 ]]; then
  GOOS=windows go build -mod=readonly -trimpath -ldflags="$flags" -o "$context/filebrowser.exe" .
  zip -jq "$out/filebrowser-$TAG-windows-amd64.zip" "$context"/{filebrowser.exe,LICENSE,archive-NOTICES.txt}
  sed "s|^    image: .*|    image: $IMAGE:$TAG|" compose.ghcr.yaml > "$out/compose.ghcr.yaml"
  test "$(docker compose -f "$out/compose.ghcr.yaml" config --images)" = "$IMAGE:$TAG"
  if [[ -s "docs/releases/$TAG.md" ]]; then
    cp "docs/releases/$TAG.md" "$out/notes.md"
  fi
fi

ref="$IMAGE:$TAG-$REVISION-$ARCH"
docker build --pull -t "$ref" \
  --label "org.opencontainers.image.source=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY" \
  --label "org.opencontainers.image.revision=$REVISION" \
  --label "org.opencontainers.image.version=$TAG" "$context"
version=$(docker run --rm --log-driver=none "$ref" version)
[[ "${version,,}" == "file browser $TAG/$revision" ]]

# Keep bootstrap credentials out of the logs and destroy the disposable volumes.
id=$(docker run -d --log-driver=none -e FB_CACHE_DIR=/config/previews -p 127.0.0.1::80 "$ref")
trap 'docker rm -fv "$id" >/dev/null' EXIT
url="http://$(docker port "$id" 80/tcp)"
curl -fsS --retry 10 --retry-all-errors --retry-delay 1 "$url/health" | jq -e '.status == "OK"'
page=$(curl -fsS "$url/")
grep -Fq 'id="app"' <<< "$page"
entry=$(sed -n 's/.*src="\(\/static\/assets\/index-[^"]*\.js\)".*/\1/p' <<< "$page" | head -n 1)
test -n "$entry"
curl -fsS "$url$entry" -o "$RUNNER_TEMP/entry.js"
cmp "$RUNNER_TEMP/entry.js" "frontend/dist/${entry#/static/}"
[[ "$(docker inspect --format '{{.State.Health.Status}}' "$id")" == healthy ]] ||
  timeout 45 bash -c 'until [[ $(docker inspect --format "{{.State.Health.Status}}" "$1") == healthy ]]; do sleep 2; done' _ "$id"
docker save "$ref" | gzip -1 > "$out/$ARCH.tar.gz"
