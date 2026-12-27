#!/usr/bin/env bash
# Fetch the Linux CPU runtime and translation weights only in the read-only notes job.
set -euo pipefail
cd "$1"

fetch() {
  curl -fsSL --retry 3 --connect-timeout 15 --max-time 300 -o "$1" "$2"
  printf '%s  %s\n' "$3" "$1" | sha256sum --check --status
}

fetch runtime.tar.gz \
  https://github.com/ggml-org/llama.cpp/releases/download/b13368/llama-b13368-bin-ubuntu-x64.tar.gz \
  20bc773e5520fd593df1cd7f51d9845f4b7e565296fbda940db739727358ba83
tar xzf runtime.tar.gz --strip-components=1
fetch translate.gguf \
  https://huggingface.co/tencent/Hy-MT3-1.8B-GGUF/resolve/02969629feae5b30a9c084179517a5de188f8862/Hy-MT3-1.8B-Q4_K_M.gguf \
  bae6e591103654ff43ef0de7d1492f6e6df1f955505f6bb2cc52e86fc399a942
