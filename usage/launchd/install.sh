#!/usr/bin/env bash
set -euo pipefail

# The Makefile has already swapped the binary. Resolve the rollback paths
# without commands that can fail, then arm the trap before any install work.
SCRIPT_DIR=.
if [[ "$0" == */* ]]; then
  SCRIPT_DIR="${0%/*}"
  SCRIPT_DIR="${SCRIPT_DIR:-/}"
fi
BIN_PATH="${T3_USAGE_BIN:-$SCRIPT_DIR/../bin/t3-usage}"
PREV_PATH="$BIN_PATH.prev"
LABEL="com.marcelocantos.t3-usage"
DOMAIN="gui/$UID"
SERVICE="$DOMAIN/$LABEL"
PLIST_DEST="${HOME:+$HOME/Library/LaunchAgents/$LABEL.plist}"
HEALTH_URL="${T3_USAGE_HEALTH_URL:-http://127.0.0.1:13707/api/plan-usage}"
STAGING=""
PLIST_NEW=""
PLIST_PREV=""
BIN_ROLLBACK=""
PLIST_REPLACING=0
RESTART_ATTEMPTED=0

loaded() { launchctl print "$SERVICE" >/dev/null 2>&1; }

answers() {
  local i
  for ((i = 1; i <= $1; i++)); do
    if curl -fsS --max-time 2 -o /dev/null "$HEALTH_URL" 2>/dev/null; then return 0; fi
    if [[ "$i" -lt "$1" ]]; then sleep 1 || return 1; fi
  done
  return 1
}

# A meter answers before it has replayed its history, so an answer alone does
# not show that the new binary can read the database. Wait until the body stops
# saying "starting", for at most $1 seconds, giving up after $2 requests in a row
# go unanswered (the meter has died and is not coming back). A failed replay
# leaves its replay_error on the snapshot the next life serves, so a meter that
# answers with one is not failing until it has died and come back with it: the
# error may be a previous binary's, which this one is about to clear. Used after
# the install and after a rollback alike.
settled() {
  local i body misses=0 answered=0 died=0
  for ((i = 1; i <= $1; i++)); do
    if body="$(curl -fsS --max-time 2 "$HEALTH_URL" 2>/dev/null)"; then
      misses=0
      answered=1
      case "$body" in
        *'"replay_error":'*) if [[ "$died" = 1 ]]; then return 1; fi ;;
        *'"starting":true'*) ;;
        *) return 0 ;;
      esac
    else
      misses=$((misses + 1))
      if [[ "$answered" = 1 ]]; then died=1; fi
      if [[ "$misses" -ge $2 ]]; then return 1; fi
    fi
    sleep 1 || return 1
  done
  return 1
}

stop() {
  if ! loaded; then return 0; fi
  launchctl bootout "$SERVICE" || return 1
  local i
  for ((i = 0; i < 20; i++)); do
    if ! loaded; then return 0; fi
    sleep 0.5 || return 1
  done
  if ! loaded; then return 0; fi
  echo "launchctl bootout left $SERVICE loaded" >&2
  return 1
}

start() {
  if ! loaded; then
    if [[ ! -f "$PLIST_DEST" ]]; then
      echo "No LaunchAgent plist to load for $LABEL." >&2
      return 1
    fi
    # Bootstrap can return an I/O error while a bootout settles.
    local attempt error
    for attempt in 1 2 3 4 5; do
      if error="$(launchctl bootstrap "$DOMAIN" "$PLIST_DEST" 2>&1)"; then
        break
      fi
      if [[ "$attempt" = 5 ]]; then
        echo "launchctl bootstrap $DOMAIN $PLIST_DEST failed: $error" >&2
        return 1
      fi
      sleep 1 || return 1
    done
  fi
  launchctl kickstart -k "$SERVICE"
}

restore_binary() {
  if [[ ! -x "$PREV_PATH" ]]; then
    echo "No $PREV_PATH to restore." >&2
    return 1
  fi
  BIN_ROLLBACK="$(mktemp "$BIN_PATH.rollback.XXXXXXXX")" &&
    cp -p "$PREV_PATH" "$BIN_ROLLBACK" &&
    mv -f "$BIN_ROLLBACK" "$BIN_PATH"
}

restore() {
  echo "$LABEL installation failed; restoring the previous installation" >&2
  local restored=1
  restore_binary || restored=0
  if [[ "$PLIST_REPLACING" = 1 ]]; then
    # Restoring the file alone cannot change a job already loaded from it.
    stop || restored=0
    if [[ -e "$PLIST_PREV" || -L "$PLIST_PREV" ]]; then
      mv -f "$PLIST_PREV" "$PLIST_DEST" || restored=0
    else
      rm -f "$PLIST_DEST" || restored=0
    fi
  fi
  if [[ "$restored" = 1 ]] &&
    { [[ "$PLIST_REPLACING" = 1 || "$RESTART_ATTEMPTED" = 1 ]] || ! loaded || ! answers 1; }; then
    # start reports its errors. A refused restart can leave the meter answering.
    start || :
  fi
  if ! settled 300 20; then
    echo "Rollback could not recover $LABEL at $HEALTH_URL." >&2
  elif [[ "$restored" = 1 ]]; then
    echo "Rolled back to $PREV_PATH; $LABEL answers again at $HEALTH_URL." >&2
  else
    echo "$LABEL answers at $HEALTH_URL. Rollback was incomplete." >&2
  fi
}

finish() {
  local status=$?
  trap - EXIT
  trap '' HUP INT TERM
  set +e
  if [[ "$status" != 0 ]]; then restore; fi
  if [[ -n "$BIN_ROLLBACK" ]]; then rm -f "$BIN_ROLLBACK"; fi
  if [[ -n "$STAGING" ]]; then
    rm -f "$STAGING/new"
    if [[ "$status" != 0 && "$PLIST_REPLACING" = 1 ]] &&
      [[ -e "$STAGING/previous" || -L "$STAGING/previous" ]]; then
      echo "The previous LaunchAgent plist is saved at $STAGING/previous." >&2
    else
      rm -f "$STAGING/previous"
      rmdir "$STAGING"
    fi
  fi
  exit "$status"
}

trap finish EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

SCRIPT_DIR="$(cd "$SCRIPT_DIR" && pwd)"
PLUGIN_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
BIN_PATH="${T3_USAGE_BIN:-$PLUGIN_DIR/bin/t3-usage}"
PREV_PATH="$BIN_PATH.prev"
if [[ -z "${HOME:-}" || -z "${USER:-}" ]]; then
  echo "HOME and USER must be set to install $LABEL." >&2
  exit 1
fi
mkdir -p "$HOME/Library/LaunchAgents" "$HOME/.local/var/log"

# Stage beside the installed file so both replacement and restoration are
# atomic renames. Keep the exact previous bytes and permissions.
STAGING="$(mktemp -d "$PLIST_DEST.install.XXXXXXXX")"
PLIST_NEW="$STAGING/new"
PLIST_PREV="$STAGING/previous"
if [[ -e "$PLIST_DEST" || -L "$PLIST_DEST" ]]; then
  if [[ ! -f "$PLIST_DEST" ]]; then
    echo "LaunchAgent plist is not a readable file: $PLIST_DEST" >&2
    exit 1
  fi
  cp -pP "$PLIST_DEST" "$PLIST_PREV"
  cp -p "$PLIST_DEST" "$PLIST_NEW"
fi
sed \
  -e "s|@BIN_PATH@|$BIN_PATH|g" \
  -e "s|@REPO_DIR@|$PLUGIN_DIR|g" \
  -e "s|@HOME@|$HOME|g" \
  -e "s|@USER@|$USER|g" \
  "$SCRIPT_DIR/$LABEL.plist.in" > "$PLIST_NEW"

if ! cmp -s "$PLIST_NEW" "$PLIST_DEST"; then
  if [[ "${LAUNCHD_SKIP_LOAD:-0}" != 1 ]]; then stop; fi
  PLIST_REPLACING=1
  mv -f "$PLIST_NEW" "$PLIST_DEST"
fi

if [[ "${LAUNCHD_SKIP_LOAD:-0}" = 1 ]]; then
  echo "Rendered $PLIST_DEST (LAUNCHD_SKIP_LOAD=1)"
  exit 0
fi

RESTART_ATTEMPTED=1
start
if ! answers 20; then
  echo "$LABEL did not answer at $HEALTH_URL" >&2
  exit 1
fi
if ! settled 300 5; then
  echo "$LABEL answered but did not finish replaying its history" >&2
  exit 1
fi
echo "Installed and started $LABEL -> $BIN_PATH (answers at $HEALTH_URL)"
