#!/bin/sh
# After installing or upgrading the package (deb and rpm).
set -e
if ! getent group larder >/dev/null; then
  groupadd --system larder
fi
if ! getent passwd larder >/dev/null; then
  useradd --system --gid larder --home-dir /nonexistent --no-create-home \
    --shell /usr/sbin/nologin --comment "Larder panel" larder
fi
if command -v udevadm >/dev/null 2>&1 && [ -d /run/udev ]; then
  udevadm control --reload || true
fi
/usr/sbin/larder-setup --no-start ||
  echo "warning: preparing the data folder failed; fix /etc/larder/larder.env and run: sudo larder-setup" >&2
# An upgrade restarts services that were running; a new install starts nothing.
if [ -d /run/systemd/system ]; then
  for unit in larder-runner larder-panel; do
    systemctl try-restart "$unit.service" || true
  done
fi
if ! systemctl is-enabled --quiet larder-panel.service 2>/dev/null; then
  cat <<'MSG'

Larder is installed but not started. Next:
  1. sudo nano /etc/larder/larder.env    (LAN_SUBNETS, PANEL_LISTEN)
  2. sudo larder-setup                           (starts the services)
Dump and container steps need Docker; see /usr/share/doc/larder/INSTALL.md.
MSG
fi
