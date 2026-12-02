#!/usr/bin/env bash
# Installs Larder from the release tarball as systemd services, under
# /usr/local. Prefer the .deb or .rpm package where you can: it also pulls in
# rsync, smartmontools, udisks2 and cryptsetup, which you install yourself here.
#   sudo ./install-native.sh             # from the unpacked tarball
#   sudo ./install-native.sh --uninstall # keeps the settings and DATA_DIR
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")/.."
die() { echo "install-native: $*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "run with sudo"
PREFIX=/usr/local
SHARE=$PREFIX/share/larder
UNITS=/etc/systemd/system

if [ "${1:-}" = --uninstall ]; then
  systemctl disable --now larder-panel.service larder-runner.service 2>/dev/null || true
  rm -f "$UNITS"/larder-{runner,panel}.service /etc/udev/rules.d/99-larder.rules \
    $PREFIX/bin/larder-{panel,runner} $PREFIX/sbin/larder-{setup,admin}
  rm -rf "$SHARE"
  systemctl daemon-reload
  echo "Removed. /etc/larder and the data folder were left as they are."
  exit 0
fi

for tool in rsync smartctl; do
  command -v "$tool" >/dev/null || die "$tool is missing: install rsync, smartmontools, udisks2 and cryptsetup first"
done
systemctl cat udisks2.service >/dev/null 2>&1 || die "udisks2 is missing: install it first"

install -m 0755 larder-panel larder-runner $PREFIX/bin/
for cmd in larder-setup larder-admin; do
  sed "s#/usr/share/larder#$SHARE#; s#/usr/bin/larder-panel#$PREFIX/bin/larder-panel#" \
    packaging/$cmd | install -m 0755 /dev/stdin $PREFIX/sbin/$cmd
done
install -d $SHARE
install -m 0755 packaging/setup-data-dir.sh $SHARE/
install -m 0644 packaging/systemd/network.conf.example $SHARE/
install -m 0644 packaging/databases.yaml.example $SHARE/
cp -r plans examples $SHARE/
for unit in runner panel; do
  sed "s#/usr/bin/#$PREFIX/bin/#" packaging/systemd/larder-$unit.service > $UNITS/larder-$unit.service
done
install -m 0644 deploy/udev/99-larder.rules /etc/udev/rules.d/
udevadm control --reload || true
if [ ! -e /etc/larder/larder.env ]; then
  install -D -m 0640 packaging/larder.env /etc/larder/larder.env
fi
getent group larder >/dev/null || groupadd --system larder
getent passwd larder >/dev/null || useradd --system --gid larder --home-dir /nonexistent \
  --no-create-home --shell /usr/sbin/nologin --comment "Larder panel" larder
$PREFIX/sbin/larder-setup --no-start
echo "Installed. Next: edit /etc/larder/larder.env, then: sudo larder-setup"
