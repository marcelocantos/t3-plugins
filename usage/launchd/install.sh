#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
BIN_PATH="${T3_USAGE_BIN:-$PLUGIN_DIR/bin/t3-usage}"
LABEL="com.marcelocantos.t3-usage"
PLIST_DEST="$HOME/Library/LaunchAgents/$LABEL.plist"
UID_NUM="$(id -u)"
DOMAIN="gui/$UID_NUM"
# What every agent and Sentinel read; the install is not done until it answers.
HEALTH_URL="${T3_USAGE_HEALTH_URL:-http://127.0.0.1:13707/api/plan-usage}"
PREV_PATH="$BIN_PATH.prev"

mkdir -p "$HOME/Library/LaunchAgents" "$HOME/.local/var/log"

PLIST_NEW="$(sed \
  -e "s|@BIN_PATH@|$BIN_PATH|g" \
  -e "s|@REPO_DIR@|$PLUGIN_DIR|g" \
  -e "s|@HOME@|$HOME|g" \
  -e "s|@USER@|$USER|g" \
  "$SCRIPT_DIR/$LABEL.plist.in")"

plist_unchanged() { [ -f "$PLIST_DEST" ] && [ "$PLIST_NEW" = "$(cat "$PLIST_DEST")" ]; }

if [ "${LAUNCHD_SKIP_LOAD:-0}" = "1" ]; then
  printf '%s\n' "$PLIST_NEW" > "$PLIST_DEST"
  echo "Rendered $PLIST_DEST (LAUNCHD_SKIP_LOAD=1)"
  exit 0
fi

loaded() { launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; }

answers() {
  local i
  for i in $(seq 1 "${1:-20}"); do
    if curl -fsS --max-time 2 -o /dev/null "$HEALTH_URL" 2>/dev/null; then return 0; fi
    sleep 1
  done
  return 1
}

# Start the service on the binary now in place. A loaded service with an
# unchanged plist is restarted where it stands (kickstart -k): it is never
# unloaded, so nothing can fail between a bootout and a bootstrap. Only a
# changed plist, or an unloaded service, goes through bootstrap, and that is
# retried because it can fail with "Input/output error" while a bootout settles.
start() {
  if loaded && plist_unchanged; then
    launchctl kickstart -k "$DOMAIN/$LABEL"
    return
  fi
  if loaded; then
    launchctl bootout "$DOMAIN/$LABEL" 2>/dev/null || true
    local i
    for i in $(seq 1 20); do loaded || break; sleep 0.5; done
  fi
  printf '%s\n' "$PLIST_NEW" > "$PLIST_DEST"
  local attempt
  for attempt in 1 2 3 4 5; do
    if launchctl bootstrap "$DOMAIN" "$PLIST_DEST" 2>/dev/null; then break; fi
    sleep 1
  done
  launchctl kickstart -k "$DOMAIN/$LABEL"
}

start
if answers 20; then
  echo "Installed and started $LABEL -> $BIN_PATH (answers at $HEALTH_URL)"
  exit 0
fi

# The new build does not answer: put the previous binary back and start that.
echo "$LABEL did not answer at $HEALTH_URL; restoring the previous binary" >&2
if [ -x "$PREV_PATH" ]; then
  cp -p "$PREV_PATH" "$BIN_PATH.rollback"
  mv "$BIN_PATH.rollback" "$BIN_PATH"
  start
  if answers 20; then
    echo "Rolled back to $PREV_PATH; $LABEL answers again. The new build is broken." >&2
  else
    echo "Rolled back to $PREV_PATH but $LABEL still does not answer." >&2
  fi
else
  echo "No $PREV_PATH to restore." >&2
fi
exit 1
