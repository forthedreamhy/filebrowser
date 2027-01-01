#!/usr/bin/env bash
set -euo pipefail
case "$ARCH/$(uname -m)" in
  amd64/x86_64|arm64/aarch64) ;;
  *) exit 1 ;;
esac
export HY_RELEASE_TAG="$TAG"
cargo build --release --locked
python3 -B tools/package.py "$TAG"
out=dist/hy
if [[ "$ARCH" == amd64 ]]; then
  sed "s|^    image: .*|    image: $IMAGE:$TAG|" compose.ghcr.yaml > "$out/compose.ghcr.yaml"
  test "$(docker compose -f "$out/compose.ghcr.yaml" config --images)" = "$IMAGE:$TAG"
fi

ref="$IMAGE:$TAG-$REVISION-$ARCH"
bash .github/scripts/test-image.sh "$ref" "$TAG" "$REVISION"
docker save "$ref" | gzip -1 > "$out/$ARCH.tar.gz"
