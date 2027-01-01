@echo off
setlocal
cd /d "%~dp0"
docker compose up -d --build || exit /b 1
echo Open http://127.0.0.1:8080 and check docker compose logs filebrowser for first login.
