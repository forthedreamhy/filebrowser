#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
test "$(uname -s)" = Linux
test -f frontend/dist/public/index.html || { echo 'Build frontend first' >&2; exit 1; }
cargo build --release --locked
mkdir -p dist
name=filebrowser-hy-rust
archive="$name-linux-$(uname -m).tar.gz"
tar -czf "dist/$archive" --transform="s|^target/release/||;s|^|$name/|" \
    target/release/filebrowser-hy frontend/dist docs/rust.zh-CN.md docs/rust-parity.zh-CN.md docs/rust-benchmark-linux-x86_64.json \
    docs/rust-resilience.zh-CN.md docs/rust-resilience-linux-x86_64.json LICENSE
cd dist
sha256sum "$archive" > "$archive.sha256"
sha256sum -c "$archive.sha256"
