#!/bin/sh
# Must be safe to run more than once, and when run.sh did not finish.
set -eu
[ -e "$SB_STATE_DIR/ours" ] || exit 0
api() { curl --silent --show-error --fail --unix-socket "${DOCKER_SOCKET:-/var/run/docker.sock}" "$@"; }
url="http://docker/containers/$SB_PARAM_CONTAINER"
# Assigned first: if Docker cannot be asked, the undo must fail, not pass.
state=$(api "$url/json")
paused=$(printf '%s' "$state" | jq -r .State.Paused)
[ "$paused" = true ] || exit 0
api -X POST "$url/unpause"
