#!/bin/sh
# Before removal. On deb "upgrade" and rpm upgrades ($1 = 1) nothing is stopped.
set -e
case "${1:-}" in
  upgrade|1) exit 0 ;;
esac
if [ -d /run/systemd/system ]; then
  systemctl disable --now larder-panel.service larder-runner.service || true
fi
