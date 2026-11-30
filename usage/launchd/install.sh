#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
BIN_PATH="${T3_USAGE_BIN:-$PLUGIN_DIR/bin/t3-usage}"
LABEL="com.marcelocantos.t3-usage"
PLIST_DEST="$HOME/Library/LaunchAgents/$LABEL.plist"

mkdir -p "$HOME/Library/LaunchAgents" "$HOME/.local/var/log"

sed \
  -e "s|@BIN_PATH@|$BIN_PATH|g" \
  -e "s|@REPO_DIR@|$PLUGIN_DIR|g" \
  -e "s|@HOME@|$HOME|g" \
  -e "s|@USER@|$USER|g" \
  "$SCRIPT_DIR/$LABEL.plist.in" > "$PLIST_DEST"

if [ "${LAUNCHD_SKIP_LOAD:-0}" = "1" ]; then
  echo "Rendered $PLIST_DEST (LAUNCHD_SKIP_LOAD=1)"
  exit 0
fi

UID_NUM="$(id -u)"
launchctl bootout "gui/$UID_NUM/$LABEL" 2>/dev/null || true
launchctl bootstrap "gui/$UID_NUM" "$PLIST_DEST"
launchctl kickstart -k "gui/$UID_NUM/$LABEL"
echo "Installed and started $LABEL -> $BIN_PATH"
