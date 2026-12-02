#!/usr/bin/env bash
# Creates the folders the app needs in DATA_DIR and copies in the default plans.
# Shared by deploy/install-host.sh (Docker) and the native packages. Run as root.
# Safe to run again: existing plans and folders are kept, and it never touches a
# disk.
#   setup-data-dir.sh <DATA_DIR> <plans folder> <panel user or uid> <panel group or gid>
set -euo pipefail
[ "$#" = 4 ] || { echo "usage: $0 DATA_DIR PLANS_SRC PANEL_USER PANEL_GROUP" >&2; exit 2; }
DATA_DIR="$1" PLANS_SRC="$2" PANEL_UID="$3" PANEL_GID="$4"
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
[[ "$DATA_DIR" =~ ^(/[A-Za-z0-9_-][A-Za-z0-9._-]*)+$ ]] ||
  { echo "DATA_DIR must be an absolute path of letters, digits, dots, dashes and underscores" >&2; exit 1; }

mkdir -p "$DATA_DIR"
# Your own files: a new folder belongs to the panel user. Existing ones are left
# as they are.
for dir in "$DATA_DIR"/documents "$DATA_DIR"/other; do
  [ -e "$dir" ] || install -d -o "$PANEL_UID" -g "$PANEL_GID" -m 0755 "$dir"
done
mkdir -p "$DATA_DIR"/config/{plans,templates,schedules,panel,runs,jobs} "$DATA_DIR"/restored "$DATA_DIR"/dumps
# Custom step types run with the runner's rights: root only may change them.
install -d -o root -g root -m 0755 "$DATA_DIR"/config/step-types
# Keys of drives that unlock by themselves: root only.
install -d -m 0700 "$DATA_DIR"/config/keys
chown "$PANEL_UID:$PANEL_GID" "$DATA_DIR"/restored "$DATA_DIR"/dumps
chmod 0750 "$DATA_DIR"/dumps
# Default plans, without replacing edited ones.
for plan in "$PLANS_SRC"/*.yaml; do
  [ -e "$plan" ] || continue
  [ -e "$DATA_DIR/config/plans/$(basename "$plan")" ] || sed "s#/srv/data#$DATA_DIR#g" "$plan" |
    install -m 0644 /dev/stdin "$DATA_DIR/config/plans/$(basename "$plan")"
done
chown -R "$PANEL_UID:$PANEL_GID" "$DATA_DIR"/config/plans "$DATA_DIR"/config/templates \
  "$DATA_DIR"/config/schedules "$DATA_DIR"/config/panel
chmod 0750 "$DATA_DIR"/config/panel
