# Building File Browser HY

Use `main` for development and pull requests. The Rust service lives in [src](src), and the Vue app in [frontend](frontend). The [legacy-go branch](https://github.com/forthedreamhy/filebrowser/tree/legacy-go) preserves the last Go-only tree.

## Build and run

Install stable Rust with rustfmt and Clippy, a native C toolchain, Node.js 24 and the pnpm version declared in `frontend/package.json`. On Windows use the MSVC Rust toolchain and Visual Studio C++ build tools. Run `task build`, `build.bat` or the following commands.

```sh
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend run build
cargo build --locked --release
mkdir -p data state
target/release/filebrowser-hy -d state/hy.json -r data -a 127.0.0.1 -p 8080
```

The initial password is printed once. Keep user files, application state and frontend resources in separate directories. Rebuild the UI after changes. The server prefers `frontend/dist` beside the executable and otherwise looks in the working directory. Use `--frontend` to select a specific build.

## Validate

```sh
cargo fmt --check
cargo clippy --locked --all-targets -- -D warnings
cargo test --locked
pnpm --dir frontend run lint
pnpm --dir frontend run test
python3 -B -m unittest discover -s .github/scripts
python3 -B tools/test-runtime.py
```

The runtime suite uses the Linux release binary, Vue build, Python 3.11+, OpenSSL, Node.js, redis-server and redis-cli. Regenerate CLI pages with `cargo run --locked -- docs --out docs/cli`. Keep the existing filenames so saved links continue working.

## Optional compatibility tests

Use a full clone on Linux for the [Go comparison suites](docs/rust.zh-CN.md#从仓库构建和验证). For a shallow checkout, fetch history with `git fetch --unshallow origin main`. Install Go 1.25+ and tar. [tools/legacy.py](tools/legacy.py) exports the reference sources from `83300a21` and test fixtures from `65d07970` into a disposable directory. Tests use the current UI for both servers. Run these suites locally or dispatch **Continuous Integration** manually. Ordinary builds, releases and deployments require no Go toolchain.

## Packaging and release

Run `sh tools/package-rust.sh` on Linux to create a local archive and checksums under `dist/hy/`. The packaging test unpacks to a temporary directory and verifies login, file transfer and restart. Use Conventional Commits. Follow the [release workflow](README.md#release-workflow) to publish a new tag from a tested main commit. Keep existing tags unchanged.
