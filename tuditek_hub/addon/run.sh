#!/bin/sh
# Starts the hub. On first start it makes the sealing key in the add-on's config folder (outside /data, so a copy
# of the data never carries the key). An existing key is never overwritten. KEY_ONLY=1 stops after the key step (tests).
KEY="${KEY_FILE:-/config/hub.key}"
HUB="${HUB_BIN:-/usr/local/bin/hub}"
if [ ! -e "$KEY" ]; then
  "$HUB" -newkey "$KEY" || exit 1
  echo "TudiTek hub: made the sealing key at $KEY. Keep a copy outside Home Assistant (password manager): without it, sealed backups and inbox text cannot be read."
fi
[ -n "$KEY_ONLY" ] && exit 0
export KEY_PATH="$KEY"
# HB14: the shadow hub Preview builds talk to (a copy of the data, actions only logged).
export SHADOW_PORT="${SHADOW_PORT:-8096}"
export HUB_PAGES_DIR="${HUB_PAGES_DIR:-/share/tuditek/boards}"
exec "$HUB"
