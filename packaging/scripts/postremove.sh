#!/bin/sh
# After removal. The data folder, its plans, settings and backups records are
# never deleted, not even on purge: they may be someone's only configuration.
set -e
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
fi
if [ "${1:-}" = purge ]; then
  rm -f /etc/systemd/system/larder-runner.service.d/data-dir.conf \
    /etc/systemd/system/larder-panel.service.d/data-dir.conf
  rmdir /etc/systemd/system/larder-runner.service.d \
    /etc/systemd/system/larder-panel.service.d 2>/dev/null || true
  echo "The data folder (DATA_DIR) was left as it is."
fi
