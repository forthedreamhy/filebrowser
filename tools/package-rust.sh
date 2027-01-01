#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
cargo build --release --locked
tag=$(target/release/filebrowser-hy version | awk '{print $NF}')
python3 -B tools/package.py "$tag"
cd dist/hy
sha256sum "filebrowser-$tag-linux-"*.tar.gz > SHA256SUMS
sha256sum -c SHA256SUMS
