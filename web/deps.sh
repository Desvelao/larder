#!/bin/sh
# Installs exactly what package-lock.json lists, if node_modules does not match
# it already. Nothing here changes the lockfile: add or update dependencies with
# "./dev.sh npm install <package>".
cd "$(dirname "$0")" || exit 1
installed=node_modules/.package-lock.json
if [ "$installed" -nt package-lock.json ] && [ "$installed" -nt package.json ]; then
  exit 0
fi
exec npm ci --no-audit --no-fund "$@"
