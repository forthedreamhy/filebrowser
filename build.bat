@echo off
setlocal
cd /d "%~dp0"
call pnpm --dir frontend install --frozen-lockfile || exit /b 1
call pnpm --dir frontend run build || exit /b 1
cargo build --release --locked || exit /b 1
echo Built target\release\filebrowser-hy.exe and frontend\dist
