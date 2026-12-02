#!/usr/bin/env bash
# One-time host preparation, run with sudo from the repository's deploy folder.
# It installs udisks2 and the udev rule and creates the folders in DATA_DIR
# (default /srv/data). It does not install Docker (see INSTALL.md) and never
# touches any disk.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
cd "$(dirname "$(readlink -f "$0")")"
DATA_DIR="${DATA_DIR:-/srv/data}"
[[ "$DATA_DIR" =~ ^(/[A-Za-z0-9_-][A-Za-z0-9._-]*)+$ ]] ||
  { echo "DATA_DIR must be an absolute path of letters, digits, dots, dashes and underscores" >&2; exit 1; }
PANEL_UID="${PANEL_UID:-${SUDO_UID:-1000}}"
PANEL_GID="${PANEL_GID:-${SUDO_GID:-1000}}"

apt-get update
apt-get install -y udisks2 exfatprogs ntfs-3g cryptsetup avahi-daemon
systemctl enable --now udisks2
install -m 0644 udev/99-larder.rules /etc/udev/rules.d/
udevadm control --reload

mkdir -p /media "$DATA_DIR"/immich/{upload,library,profile} "$DATA_DIR"/immich-db
../packaging/setup-data-dir.sh "$DATA_DIR" ../plans "$PANEL_UID" "$PANEL_GID"
echo "Done. Panel files are owned by $PANEL_UID:$PANEL_GID; use these in .env,"
echo "with DATA_DIR=$DATA_DIR."
