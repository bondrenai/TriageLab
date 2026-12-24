#!/bin/sh
# /usr/local/bin/runThumbnail.sh (cron: 30 1 * * *)
set -eu
cd /opt/thumbnail
exec python3 worker.py --workers 2 --env-file /etc/thumbnail.env "$@"
