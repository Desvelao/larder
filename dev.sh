#!/usr/bin/env bash
# Development entry point. Everything runs in Docker; nothing is installed on the host.
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"

export DEV_UID="$(id -u)"
export DEV_GID="$(id -g)"
export DOCKER_GID="$(stat -c '%g' /var/run/docker.sock)"

# The data folder as the containers, and therefore plans, see it.
export DATA_DIR="${DATA_DIR:-/srv/data}"

BASE=.dev # where the simulated data and drives live; ".demo" for the demo
DRIVES=$BASE/drives
compose() { docker compose -f docker-compose.dev.yml "$@"; }
tools() { compose run --rm --no-deps -T tools "$@"; }
node() {
  docker run --rm -u "$DEV_UID:$DEV_GID" -e HOME=/tmp -e APP_NAME -v "$PWD:/src" -w /src/web node:22-alpine "$@"
}
die() { echo "error: $*" >&2; exit 1; }
[[ "$DATA_DIR" =~ ^(/[A-Za-z0-9_-][A-Za-z0-9._-]*)+$ ]] ||
  die "DATA_DIR must be an absolute path of letters, digits, dots, dashes and underscores"

# The app's name, defined only in app.env. Builds get it as an argument: Go through
# GOFLAGS (-ldflags -X), the web build through APP_NAME, images through labels.
APP_NAME="$(sed -n 's/^APP_NAME=//p' app.env)"
[[ "$APP_NAME" =~ ^[A-Z][A-Za-z0-9]*$ ]] || die "APP_NAME in app.env must be one word starting with a capital letter"
export APP_NAME APP_SLUG="${APP_NAME,,}"
export GOFLAGS="-buildvcs=false -ldflags=-X=server-backup/internal/version.Name=$APP_NAME"

# Creates the simulated data folder. Existing files are left alone.
seed() {
  mkdir -p $BASE/run "$DRIVES"/{plugged,unplugged} $BASE/data/config/{plans,templates,schedules,panel,runs,step-types} \
    $BASE/data/immich/{library,upload} $BASE/data/documents $BASE/data/other $BASE/data/restored $BASE/data/dumps \
    $BASE/sources/photos
  for p in plans/*.yaml; do
    [ -e "$BASE/data/config/plans/$(basename "$p")" ] ||
      sed "s#/srv/data#$DATA_DIR#g" "$p" > "$BASE/data/config/plans/$(basename "$p")"
  done
  for t in examples/step-types/*/; do
    [ -e "$BASE/data/config/step-types/$(basename "$t")" ] || cp -r "${t%/}" $BASE/data/config/step-types/
  done
  # The stand-in database, reached through its socket as if it ran on the host.
  [ -e $BASE/data/config/databases.yaml ] ||
    printf 'servers:\n  dev-postgres: {type: postgres, socket: /run/host-postgresql, user: postgres, test_image: postgres:16-alpine}\n' \
      > $BASE/data/config/databases.yaml
  # The runner refuses step types that others could change.
  chmod -R go-w $BASE/data/config/step-types
  if [ -z "$(ls -A $BASE/data/immich/library)" ]; then
    mkdir -p $BASE/data/immich/library/2026/{09,10}
    for i in $(seq 1 40); do
      head -c 65536 /dev/urandom > "$BASE/data/immich/library/2026/10/IMG_$i.jpg"
    done
    echo "meeting notes" > $BASE/data/documents/notes.txt
    echo "scratch" > $BASE/data/documents/ignore-me.tmp
    echo "misc" > $BASE/data/other/misc.txt
  fi
  # A folder outside the data folder, listed in SOURCE_DIRS.
  if [ -z "$(ls -A $BASE/sources/photos)" ]; then
    for i in 1 2 3; do head -c 32768 /dev/urandom > "$BASE/sources/photos/holiday-$i.jpg"; done
  fi
}

drive_cmd() {
  seed
  local action="${1:-list}" id="${2:-}"
  if [ "$action" != list ]; then
    [[ "$id" =~ ^[a-z0-9][a-z0-9-]*$ ]] || die "drive id must match [a-z0-9-]"
  fi
  case "$action" in
    add)
      # drive add <id> [label] [fstype] [free-bytes]
      [ ! -e "$DRIVES/plugged/$id" ] && [ ! -e "$DRIVES/unplugged/$id" ] || die "drive $id already exists"
      local label="${3:-${id^^}}" fstype="${4:-ext4}" free="${5:-0}"
      local uuid; uuid="$(cat /proc/sys/kernel/random/uuid)"
      # "blank" is an unformatted disk, to try making an encrypted drive.
      if [ "$fstype" = blank ]; then fstype=""; uuid=""; fi
      mkdir -p "$DRIVES/plugged/$id/data"
      printf '{"uuid":"%s","label":"%s","fstype":"%s","size_bytes":2000000000000,"free_bytes":%s}\n' \
        "$uuid" "$label" "$fstype" "$free" > "$DRIVES/plugged/$id/drive.json"
      echo "added and plugged $id (${uuid:+uuid }${uuid:-blank, unformatted})"
      ;;
    plug) mv "$DRIVES/unplugged/$id" "$DRIVES/plugged/$id"; echo "plugged $id" ;;
    unplug) mv "$DRIVES/plugged/$id" "$DRIVES/unplugged/$id"; echo "unplugged $id" ;;
    health)
      # drive health <id> ok|warn|fail : simulate its SMART data
      local file="$DRIVES/plugged/$id/drive.json" smart passed=true reallocated=0
      [ -f "$file" ] || die "drive $id is not plugged in"
      case "${3:-}" in
        ok) ;;
        warn) reallocated=24 ;;
        fail) passed=false reallocated=512 ;;
        *) die "usage: ./dev.sh drive health <id> ok|warn|fail" ;;
      esac
      smart="{\"smart_status\":{\"passed\":$passed},\"temperature\":{\"current\":36},\"ata_smart_attributes\":{\"table\":[{\"id\":5,\"raw\":{\"value\":$reallocated}}]}}"
      sed -i "s/,\"smart\":.*}$/}/; s/}$/,\"smart\":$smart}/" "$file"
      echo "health of $id set to $3 (shown after replugging, or within 10 minutes)"
      ;;
    list)
      for state in plugged unplugged; do
        for d in "$DRIVES/$state"/*/; do
          [ -e "$d/drive.json" ] && echo "$state $(basename "$d") $(cat "$d/drive.json")"
        done
      done
      ;;
    *) die "usage: ./dev.sh drive add|plug|unplug|health|list [id] [label] [fstype] [free-bytes]" ;;
  esac
}

demo_compose() {
  docker compose -p "$APP_SLUG-demo" --env-file .demo/env -f deploy/compose.yml -f deploy/compose.demo.yml "$@"
}

# Writes .demo/env from this machine's network and user.
demo_env() {
  local ip cidr
  ip="${LAN_IP:-$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')}"
  [ -n "$ip" ] || die "cannot detect the LAN address; run with LAN_IP=<address>"
  cidr="${LAN_SUBNETS:-$(ip -4 -o addr show | awk -v ip="$ip" 'index($4, ip "/") == 1 { print $4; exit }')}"
  [ -n "$cidr" ] || die "cannot detect the network of $ip; run with LAN_SUBNETS=<cidr>"
  cat > .demo/env <<EOF
LAN_IP=$ip
LAN_SUBNETS=$cidr
PANEL_PORT=${DEMO_PORT:-8443}
PANEL_HOSTNAMES=$(uname -n),$(uname -n).local
PANEL_UID=$DEV_UID
PANEL_GID=$DEV_GID
DOCKER_GID=$DOCKER_GID
DEMO_DIR=$PWD/.demo
DATA_DIR=$DATA_DIR
TZ=$(timedatectl show -p Timezone --value 2>/dev/null || echo Etc/UTC)
IMAGE_REPO=local
LARDER_VERSION=demo
EOF
}

demo_cmd() {
  BASE=.demo DRIVES=.demo/drives
  local action="${1:-help}"
  shift || true
  case "$action" in
    up)
      seed
      demo_env
      demo_compose up -d --build --wait
      ( . .demo/env; echo "Demo panel: https://$LAN_IP:$PANEL_PORT  (allowed network: $LAN_SUBNETS)" )
      ;;
    down) demo_compose down ;;
    logs) demo_compose logs "$@" ;;
    ps) demo_compose ps ;;
    drive) drive_cmd "$@" ;;
    reset)
      [ ! -f .demo/env ] || demo_compose down -v
      # The runner writes as root, so remove the data from a container.
      [ ! -d .demo ] || docker run --rm -v "$PWD:/src" alpine:3 rm -rf /src/.demo
      ;;
    *) die "usage: ./dev.sh demo up|down|ps|logs|drive|reset" ;;
  esac
}

# Tarballs, .deb and .rpm in dist/, built by GoReleaser from a scratch copy of
# the tree with the web app in internal/webui/dist. The tree is not changed.
release_cmd() {
  local mode=--snapshot
  if [ "${1:-}" = --tagged ]; then
    [ -d .git ] || die "a tagged release needs a git repository with a tag on HEAD"
    mode=""
  fi
  node sh -c './deps.sh --silent && npm run build'
  docker build -q -t "$APP_SLUG-release" - < docker/release.Dockerfile >/dev/null
  rm -rf dist && mkdir dist
  docker run --rm -u "$DEV_UID:$DEV_GID" -v "$PWD:/repo:ro" -v "$PWD/dist:/out" \
    -e APP_NAME -v "$APP_SLUG-release-cache:/cache" "$APP_SLUG-release" sh -euc '
      mkdir src && cd src
      tar -C /repo --exclude=./.dev --exclude=./.demo --exclude=./web/node_modules \
        --exclude=./dist --exclude=.env -cf - . | tar -xf -
      if [ ! -d .git ]; then
        git init -q && git add -A
        git -c user.name=release -c user.email=release@localhost commit -qm snapshot
      fi
      # The placeholder is replaced by the built web app, which git must ignore.
      git update-index --assume-unchanged internal/webui/dist/index.html
      cp -r /repo/web/dist/. internal/webui/dist/
      goreleaser release --clean '"$mode"'
      cp -r dist/. /out/'
  ls -1 dist/*.tar.gz dist/*.deb dist/*.rpm dist/checksums.txt
}

# Image labels that name the app (the Dockerfiles add the version), one per line.
image_labels() {
  printf "%s\n" --label "org.opencontainers.image.title=$APP_NAME $1" \
    --label "org.opencontainers.image.source=https://github.com/OWNER/$APP_SLUG"
}

# Production images. Without --push, for this machine only; with --push, for
# amd64 and arm64 to IMAGE_REPO (e.g. ghcr.io/<owner>), tagged with the version
# and, for x.y.z, with x.y and latest.
images_cmd() {
  local push="" version repo tags labels c
  if [ "${1:-}" = --push ]; then push=1; shift; fi
  version="${1:-dev}"
  [[ "$version" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || die "invalid version $version"
  repo="${IMAGE_REPO:-}"
  for c in panel runner; do
    mapfile -t labels < <(image_labels "$c")
    if [ -z "$push" ]; then
      docker build --build-arg VERSION="$version" "${labels[@]}" -f docker/$c.Dockerfile \
        -t "$APP_SLUG-$c:$version" -t "$APP_SLUG-$c" .
      continue
    fi
    [[ "$repo" =~ ^[a-z0-9.-]+(:[0-9]+)?/[a-z0-9._/-]+$ ]] || die "set IMAGE_REPO, e.g. IMAGE_REPO=ghcr.io/<owner>"
    tags=(-t "$repo/$APP_SLUG-$c:$version")
    if [[ "$version" =~ ^v?([0-9]+)\.([0-9]+)\.[0-9]+$ ]]; then
      tags+=(-t "$repo/$APP_SLUG-$c:${BASH_REMATCH[1]}.${BASH_REMATCH[2]}" -t "$repo/$APP_SLUG-$c:latest")
    fi
    docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION="$version" "${labels[@]}" \
      --provenance=mode=max --sbom=true -f docker/$c.Dockerfile "${tags[@]}" --push .
  done
}

case "${1:-help}" in
  up)
    seed
    compose up -d --build
    echo "Web (hot reload): http://localhost:${WEB_PORT:-5173}"
    echo "API:              http://localhost:${PANEL_PORT:-8080}"
    ;;
  down) compose --profile tools --profile mariadb down ;;
  restart) compose restart runner panel ;;
  logs) shift; compose logs "$@" ;;  # add -f to follow
  ps) compose ps ;;
  reset)
    # Keeps the Go build cache volumes; only development data is removed.
    compose --profile tools --profile mariadb down
    rm -rf .dev
    ;;
  drive) shift; drive_cmd "$@" ;;
  demo) shift; demo_cmd "$@" ;;
  go) shift; compose build -q tools; tools go "$@" ;;
  npm) shift; node npm "$@" ;;
  test)
    seed
    compose build -q tools
    compose --profile tools up -d --wait postgres mariadb
    tools go test ./...
    node sh -c './deps.sh --silent && npm run typecheck && npm test'
    ;;
  lint)
    # Installed files spell the app name out; they must agree with app.env.
    for f in packaging/systemd/$APP_SLUG-{panel,runner}.service packaging/$APP_SLUG-{setup,admin} \
      packaging/$APP_SLUG.env deploy/udev/99-$APP_SLUG.rules; do
      [ -e "$f" ] || die "$f is missing: installed files must follow APP_NAME in app.env"
    done
    grep -q "^project_name: $APP_SLUG\$" .goreleaser.yaml || die ".goreleaser.yaml: project_name must be $APP_SLUG"
    grep -q "/$APP_SLUG-runner:" deploy/compose.yml || die "deploy/compose.yml must name the $APP_SLUG images"
    compose build -q tools
    tools sh -c 'test -z "$(gofmt -l cmd internal)" || { gofmt -l cmd internal; exit 1; }; go vet ./...'
    node sh -c './deps.sh --silent && npm run typecheck'
    ;;
  e2e) shift; seed; scripts/e2e.sh "$@" ;;
  build)
    for c in panel runner; do
      mapfile -t labels < <(image_labels "$c")
      docker build "${labels[@]}" -f docker/$c.Dockerfile -t "$APP_SLUG-$c" .
    done
    ;;
  release) shift; release_cmd "$@" ;;
  docs-pdf)
    docker build -q -t "$APP_SLUG-docs" - < docker/docs.Dockerfile >/dev/null
    docker run --rm -u "$DEV_UID:$DEV_GID" -v "$PWD:/repo:ro" -e APP_NAME -v "$PWD/docs:/out" "$APP_SLUG-docs" \
      python3 -I /repo/scripts/docs-pdf.py /repo "/out/$APP_SLUG-docs.pdf"
    echo "docs/$APP_SLUG-docs.pdf"
    ;;
  images) shift; images_cmd "$@" ;;
  *)
    cat <<'EOF'
usage: ./dev.sh <command>
  up | down | restart | ps | logs [service] | reset
  drive add|plug|unplug|health|list [id] [label] [fstype|blank] [free-bytes]
  test | lint | e2e | build
  release [--tagged]                 tarballs, .deb and .rpm in dist/ (snapshot unless --tagged)
  images [--push] [version]          production images; --push: multi-arch to IMAGE_REPO
  docs-pdf                           rebuild the PDF in docs/ from the Markdown
  demo up|down|ps|logs|drive|reset   production images on the LAN, simulated drives
  go <args> | npm <args>
EOF
    ;;
esac
