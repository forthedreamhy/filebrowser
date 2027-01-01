#!/bin/sh
set -eu
if [ -f /database/filebrowser.db ] && [ ! -f "$FB_DATABASE" ] && [ "$#" -eq 0 ]; then
    echo 'Go database detected. Migrate a stopped backup to a separate JSON database before starting.' >&2
    exit 1
fi
exec /app/filebrowser-hy "$@"
