#!/bin/sh
set -eu
api() { curl --silent --show-error --fail --unix-socket "${DOCKER_SOCKET:-/var/run/docker.sock}" "$@"; }
url="http://docker/containers/$SB_PARAM_CONTAINER"
# Assigned first: a failing request inside a test would not stop the script.
state=$(api "$url/json")
paused=$(printf '%s' "$state" | jq -r .State.Paused)
if [ "$paused" = true ]; then
  echo "::detail already paused; left paused"
  exit 0
fi
# Noted first, so undo.sh knows even if this script is stopped half way.
touch "$SB_STATE_DIR/ours"
api -X POST "$url/pause"
echo "::detail paused $SB_PARAM_CONTAINER"
