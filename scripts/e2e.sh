#!/usr/bin/env bash
# End-to-end test against the running development stack (./dev.sh up):
# set up, block an unknown drive, trust it, preview and back up, restore the
# database by hand, restore a file and run a restore test from the panel, make a
# plan from a template with a hook, retention and snapshots, eject; then roles,
# audit, a scheduled dump, an encrypted drive, and export into a fresh panel.
# Run it with: ./dev.sh e2e
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")/.."

export DATA_DIR="${DATA_DIR:-/srv/data}"
: "${APP_SLUG:?run it with ./dev.sh e2e, which reads the app name from app.env}"
DRIVE="e2e-$$"
PASSWORD="${E2E_PASSWORD:-development-password}"
SCRATCH="backup-e2e-restore-$$"
HOOKED="backup-e2e-app-$$"
SAFE="safe-$$"
OPERATOR="op$$"
FRESH="backup-e2e-fresh-$$"
compose() { docker compose -f docker-compose.dev.yml "$@"; }
in_panel() { compose exec -T panel "$@"; }
step() { printf '\n== %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

# api METHOD PATH [JSON] -> sets STATUS and BODY
api() {
  local out
  out="$(in_panel curl -sS -b /tmp/e2e.jar -c /tmp/e2e.jar -X "$1" -H 'X-Backup-Panel: 1' \
    -H 'Content-Type: application/json' ${3:+--data "$3"} -w '\n%{http_code}' "http://localhost:8080/api$2")"
  STATUS="${out##*$'\n'}"
  BODY="${out%$'\n'*}"
}
want() { [ "$STATUS" = "$1" ] || fail "expected HTTP $1, got $STATUS: $BODY"; }
json() { jqc -r "$1" <<<"$BODY"; }
jqc() { in_panel jq "$@"; }

# What the test changes besides its own drives, so that cleanup can put it back.
SCHEDULE_FILE=".dev/data/config/schedules/dumps.yaml"
KEPT="$(mktemp -d)" # holds the schedule that was there, and marks the start
[ ! -f "$SCHEDULE_FILE" ] || cp -p "$SCHEDULE_FILE" "$KEPT/dumps.yaml"

# Runs however the test ends, so nothing in it may stop it half way.
cleanup() {
  set +e
  docker rm -f "$SCRATCH" "$HOOKED" "$FRESH" >/dev/null 2>&1

  # The schedule: the test's own dump must not keep running every day.
  if [ -f "$KEPT/dumps.yaml" ]; then
    cp -p "$KEPT/dumps.yaml" "$SCHEDULE_FILE"
  else
    rm -f "$SCHEDULE_FILE"
  fi
  find .dev/data/config/schedules/.versions -type f -newer "$KEPT" -delete 2>/dev/null

  # Only an administrator may remove users and drives, and the test may have
  # stopped while signed in as someone else.
  api POST /logout >/dev/null 2>&1
  api POST /login "{\"username\":\"admin\",\"password\":\"$PASSWORD\"}" >/dev/null 2>&1
  if api GET /users >/dev/null 2>&1 && [ "$STATUS" = 200 ]; then
    id="$(json ".[] | select(.username == \"$OPERATOR\") | .id" 2>/dev/null)"
    [ -z "$id" ] || api POST "/users/$id/delete" "{\"password\":\"$PASSWORD\"}" >/dev/null 2>&1
  fi
  for name in "$DRIVE" "$SAFE"; do
    api POST /drives/remove "{\"name\":\"$name\"}" >/dev/null 2>&1
    [ "$STATUS" = 200 ] || [ "$STATUS" = 400 ] || echo "cleanup: could not remove the trusted drive $name (HTTP $STATUS)" >&2
    rm -rf ".dev/drives/plugged/$name" ".dev/drives/unplugged/$name"
  done

  for plan in "$DRIVE" "$DRIVE-tmpl" "$SAFE"; do
    rm -rf ".dev/data/config/plans/$plan.yaml" ".dev/data/config/plans/.versions/$plan"
  done
  rm -rf ".dev/data/config/templates/$DRIVE.yaml" ".dev/data/config/templates/.versions/$DRIVE"
  rm -rf ".dev/data/dumps/e2e-$$" ".dev/data/config/dumpstate/e2e-$$.json" ".dev/data/other/e2e-$$.txt"
  rm -rf .dev/data/restored/*-"$DRIVE"
  rm -rf "$KEPT"
}
trap cleanup EXIT

step "Wait for the panel and runner"
# The first start compiles the Go code, which can take a few minutes.
ready() {
  in_panel curl -fsS http://localhost:8080/api/session >/dev/null 2>&1 &&
    in_panel curl -fsS --unix-socket /run/$APP_SLUG/runner.sock http://runner/v1/status >/dev/null 2>&1
}
for _ in $(seq 1 300); do ready && break; sleep 1; done
ready || fail "the stack is not ready; see ./dev.sh logs runner panel"
api GET /session; want 200
if [ "$(json .setupRequired)" = true ]; then
  api POST /setup "{\"username\":\"admin\",\"password\":\"$PASSWORD\"}"; want 200
else
  api POST /login "{\"username\":\"admin\",\"password\":\"$PASSWORD\"}"
  [ "$STATUS" = 200 ] || fail "the panel is already set up; run with E2E_PASSWORD=<admin password>, or ./dev.sh reset"
fi
api GET /status; want 200
[ "$(json '.drives | length')" = 0 ] || fail "unplug the simulated drives first (./dev.sh drive list)"

step "Plug in an unknown drive"
./dev.sh drive add "$DRIVE" >/dev/null
before="$(find ".dev/drives/plugged/$DRIVE" -printf '%P %s %T@\n' | sort)"
api GET /status; want 200
[ "$(json '.drives[0].trustedName // "none"')" = none ] || fail "drive should be unknown"
[ "$(json '.drives[0].mountPoint // "none"')" = none ] || fail "unknown drive must not be mounted"
UUID="$(json '.drives[0].uuid')"

step "A plan naming it is rejected until it is trusted"
YAML="$(sed "s/trusted_drives: \[larder\]/trusted_drives: [$DRIVE]/; s/min_free_after: 20GB/min_free_after: 1MB/; s#/srv/data#$DATA_DIR#g" plans/monthly-usb.yaml)"
# The default plan has no database; add the stand-in Immich one and its photos.
YAML="$(printf '%s\n' "$YAML" | awk -v data="$DATA_DIR" '{ print } /^steps:/ {
  print "  - {name: Photos database, type: postgres_dump, container: immich_postgres, database: immich, dest: Databases/immich/}"
  print "  - name: Photos & videos"
  print "    type: copy"
  print "    source: " data "/immich"
  print "    dest: Photos/"
  print "    exclude: [\"/thumbs/*/\", \"/encoded-video/*/\", \"/postgres/\", \"/backups/\"]"
}')"
payload="$(printf '%s' "$YAML" | jqc -Rs '{yaml: .}')"
api PUT "/plans/$DRIVE" "$payload"; want 422
[ "$before" = "$(find ".dev/drives/plugged/$DRIVE" -printf '%P %s %T@\n' | sort)" ] || fail "unknown drive was written to"

step "Trust it and save the plan"
api POST /drives/trust "{\"uuid\":\"$UUID\",\"name\":\"$DRIVE\",\"password\":\"wrong-password\"}"; want 403
api POST /drives/trust "{\"uuid\":\"$UUID\",\"name\":\"$DRIVE\",\"password\":\"$PASSWORD\"}"; want 200
api PUT "/plans/$DRIVE" "$payload"; want 200

step "Dry run"
api POST "/plans/$DRIVE/dryrun"; want 200
[ "$(json .fits)" = true ] || fail "dry run: $BODY"
PREDICTED="$(json '[.steps[] | [.added, .updated]] | tostring')"

step "Back up"
api POST /runs "{\"plan\":\"$DRIVE\"}"; want 200
RUN="$(json .id)"
for _ in $(seq 1 120); do
  api GET "/runs/$RUN"; want 200
  [ "$(json .status)" != running ] && break
  sleep 1
done
[ "$(json .status)" = completed ] || { api GET "/runs/$RUN/log"; fail "run did not complete: $BODY"; }
echo "added $(json .filesAdded) files, deleted $(json .filesDeleted)"
ACTUAL="$(json '[.steps[] | [.filesAdded, .filesUpdated]] | tostring')"
[ "$PREDICTED" = "$ACTUAL" ] || fail "dry run predicted $PREDICTED, the run did $ACTUAL"

DATA=".dev/drives/plugged/$DRIVE/data"
diff -r --exclude=thumbs --exclude=encoded-video .dev/data/immich "$DATA/Photos" || fail "photos differ"
diff -r --exclude='*.tmp' .dev/data/documents "$DATA/Documents" || fail "documents differ"
diff -r .dev/data/other "$DATA/Other" || fail "other files differ"
[ -f "$DATA/.$APP_SLUG/$RUN/manifest.json" ] && [ -f "$DATA/.$APP_SLUG/$RUN/run.log" ] || fail "no manifest or log"

step "Restore the database from the drive into a scratch server"
DUMP="$(ls "$DATA"/Databases/immich/immich-*.sql.gz)"
(cd "$(dirname "$DUMP")" && sha256sum -c "$(basename "$DUMP").sha256")
docker run -d --name "$SCRATCH" -e POSTGRES_PASSWORD=restore -e POSTGRES_DB=immich postgres:16-alpine >/dev/null
for _ in $(seq 1 60); do
  docker exec "$SCRATCH" pg_isready -h 127.0.0.1 -U postgres -d immich >/dev/null 2>&1 && break
  sleep 1
done
gunzip -c "$DUMP" | docker exec -i "$SCRATCH" psql -q -v ON_ERROR_STOP=1 -U postgres -d immich >/dev/null
query='SELECT count(*), md5(string_agg(id || path || taken_at, $$,$$ ORDER BY id)) FROM assets'
original="$(docker exec immich_postgres psql -U postgres -d immich -Atc "$query")"
restored="$(docker exec "$SCRATCH" psql -U postgres -d immich -Atc "$query")"
[ "$original" = "$restored" ] || fail "restored database differs: $original / $restored"
echo "restored rows match ($restored)"

wait_job() {
  for _ in $(seq 1 240); do
    api GET /jobs; want 200
    [ "$(json ".[] | select(.id == \"$1\") | .status")" != running ] && return
    sleep 1
  done
  fail "job $1 did not finish"
}
job() { json ".[] | select(.id == \"$JOB\") | $1"; }

step "Restore a file from the panel"
api GET "/drives/$UUID/files?path=Documents"; want 200
[ "$(json '[.entries[].name] | index("notes.txt") != null')" = true ] || fail "browse: $BODY"
live="$(sha256sum .dev/data/documents/notes.txt)"
api POST /restore "{\"uuid\":\"$UUID\",\"paths\":[\"Documents/notes.txt\"]}"; want 200
JOB="$(json .id)"; wait_job "$JOB"
[ "$(job .status)" = completed ] || fail "restore: $BODY"
restored_file=".dev/data/restored/$JOB-$DRIVE/Documents/notes.txt"
cmp "$restored_file" .dev/data/documents/notes.txt || fail "restored file differs"
[ "$live" = "$(sha256sum .dev/data/documents/notes.txt)" ] || fail "live data changed"
rm -rf ".dev/data/restored/$JOB-$DRIVE"

step "Restore test from the panel"
api POST /restore-test "{\"uuid\":\"$UUID\",\"plan\":\"$DRIVE\",\"sampleFiles\":20}"; want 200
JOB="$(json .id)"; wait_job "$JOB"
[ "$(job .result)" = passed ] || fail "restore test: $(job .)"
job '.items[] | "\(.name): \(.detail)"'
api GET /status; want 200
[ "$(json ".restoreChecks[\"$UUID\"].due")" = false ] || fail "the test should no longer be due"
[ -z "$(docker ps -aq --filter "label=$APP_SLUG.restore-test")" ] || fail "a scratch container was left behind"

step "Make a plan from a template, with a hook, retention and snapshots"
docker run -d --name "$HOOKED" postgres:16-alpine sleep 600 >/dev/null
mkdir -p .dev/data/config/templates
cat > ".dev/data/config/templates/$DRIVE.yaml" <<'YAML'
template: 1
name: E2E
fields:
  - {id: drive, label: Drive, type: drive}
  - {id: app, label: App, type: container}
  - {id: keep, label: Keep, type: number, min: 1, max: 5}
plan:
  version: 1
  name: E2E tooling
  target:
    trusted_drives:
      - ${drive}
  steps:
    - name: Stop app
      type: container_stop
      container: ${app}
    - name: Database
      type: postgres_dump
      container: immich_postgres
      database: immich
      dest: Tooling/db/
      retention:
        keep_last: ${keep}
    - name: Documents
      type: copy
      source: /srv/data/documents
      dest: Tooling/documents/
      snapshot: true
    - name: Start app
      type: container_start
      container: ${app}
    - name: Verify
      type: verify
      sample_files: 20
YAML
sed -i "s#/srv/data#$DATA_DIR#g" ".dev/data/config/templates/$DRIVE.yaml"
values() { printf '{"values":{"drive":"%s","app":"%s","keep":"%s"}}' "$DRIVE" "$1" "$2"; }
api POST "/templates/$DRIVE/render" "$(values "$APP_SLUG-dev-runner-1" 9)"; want 200
[ "$(json '[.errors[].field] | join(",")')" = "app,keep" ] || fail "bad values were accepted: $BODY"
[ "$(json '.yaml // "none"')" = none ] || fail "a plan was made from bad values"
api POST "/templates/$DRIVE/render" "$(values "$HOOKED" 1)"; want 200
[ "$(json .validation.valid)" = true ] || fail "render: $BODY"
api PUT "/plans/$DRIVE-tmpl" "$(jqc -c '{yaml: .yaml}' <<<"$BODY")"; want 200
run_plan() {
  api POST /runs "{\"plan\":\"$1\"}"; want 200
  RUN="$(json .id)"
  for _ in $(seq 1 120); do
    api GET "/runs/$RUN"; want 200
    [ "$(json .status)" != running ] && break
    sleep 1
  done
  [ "$(json .status)" = completed ] || { api GET "/runs/$RUN/log"; fail "run did not complete: $BODY"; }
}
run_plan "$DRIVE-tmpl"
sleep 1
run_plan "$DRIVE-tmpl"
[ "$(json .filesDeleted)" = 1 ] || fail "retention should have removed one dump: $BODY"
[ "$(docker inspect -f '{{.State.Running}}' "$HOOKED")" = true ] || fail "the container was not started again"
[ "$(ls "$DATA"/Tooling/db/*.sql.gz | wc -l)" = 1 ] || fail "expected one dump"
mapfile -t SNAPS < <(ls -d "$DATA"/Tooling/documents/*/)
[ "${#SNAPS[@]}" = 2 ] || fail "expected two snapshots: ${SNAPS[*]}"
[ "$(stat -c %i "${SNAPS[0]}notes.txt")" = "$(stat -c %i "${SNAPS[1]}notes.txt")" ] || fail "unchanged files are not hard links"
[ -f "$DATA/Documents/notes.txt" ] || fail "retention or snapshots touched another folder"

step "Safely eject"
api POST /drives/eject "{\"uuid\":\"$UUID\"}"; want 200
api GET /status; want 200
[ "$(json ".ejected | map(select(.uuid == \"$UUID\")) | length")" = 1 ] || fail "not reported as ejected"
[ -d ".dev/drives/unplugged/$DRIVE" ] || fail "drive still plugged in"
api GET "/runs"; want 200
[ "$(json ".[0].id")" = "$RUN" ] || fail "run missing from history"

step "Plug-and-go: plug in, back up and eject unattended"
AUTO="$(printf '%s\nremind_after_days: 30\nplug_and_go:\n  drives: [%s]\n  eject: on_success\n' "$YAML" "$DRIVE" | jqc -Rs '{yaml: .}')"
api GET "/plans/$DRIVE"; want 200
api PUT "/plans/$DRIVE" "$(jqc -c --arg hash "$(json .hash)" '. + {hash: $hash}' <<<"$AUTO")"; want 200
echo "unattended" > ".dev/data/other/e2e-$$.txt"
sleep 3 # the runner must have seen the drive gone
./dev.sh drive plug "$DRIVE" >/dev/null
for _ in $(seq 1 90); do
  [ -d ".dev/drives/unplugged/$DRIVE" ] && break
  sleep 1
done
[ -f ".dev/drives/unplugged/$DRIVE/data/Other/e2e-$$.txt" ] || fail "plug-and-go did not back up and eject"
rm -f ".dev/data/other/e2e-$$.txt"
sleep 2
api GET /status; want 200
[ "$(json '.run.trigger + " " + .run.status + " " + (.run.ejected | tostring)')" = "plug_and_go completed true" ] || fail "run: $(json .run)"

step "An operator can run backups but not change anything"
api POST /users "{\"username\":\"$OPERATOR\",\"password\":\"$PASSWORD\",\"role\":\"operator\",\"adminPassword\":\"$PASSWORD\"}"; want 200
api POST /logout; want 200
api POST /login "{\"username\":\"$OPERATOR\",\"password\":\"$PASSWORD\"}"; want 200
api GET /plans; want 200
api PUT "/plans/$DRIVE" '{"yaml":"x"}'; want 403
api POST /drives/trust '{"uuid":"x","name":"y"}'; want 403
api GET /audit; want 403
api POST /config/export '{}'; want 403
api POST /logout; want 200
api POST /login "{\"username\":\"admin\",\"password\":\"$PASSWORD\"}"; want 200
api GET "/audit?q=$OPERATOR"; want 200
[ "$(json '[.[] | select(.action == "Plan saved" and (.outcome | startswith("refused")))] | length')" = 1 ] || fail "refusal not in the audit log: $BODY"
api GET /users; want 200
api POST "/users/$(json ".[] | select(.username == \"$OPERATOR\") | .id")/delete" "{\"password\":\"$PASSWORD\"}"; want 200

step "A scheduled database dump to the server"
api GET /dumps; want 200
HASH="$(json .hash)"
SCHEDULE="$(printf 'dumps:\n  - {name: e2e-%s, type: postgres_dump, container: immich_postgres, database: immich, every: day, at: "03:00", retention: {keep_last: 1}}\n' "$$")"
payload="$(printf '%s' "$SCHEDULE" | jqc -Rs --arg hash "$HASH" --arg password "$PASSWORD" '{yaml: ., hash: $hash, password: $password}')"
api PUT /dumps "$payload"; want 200
for round in 1 2; do
  api POST "/dumps/e2e-$$/run"; want 200
  for _ in $(seq 1 60); do
    api GET /health; want 200
    [ "$(json ".dumps[] | select(.name == \"e2e-$$\") | .status")" != running ] && break
    sleep 1
  done
  [ "$(json ".dumps[] | select(.name == \"e2e-$$\") | .status")" = completed ] || fail "dump: $BODY"
  sleep 1
done
[ "$(ls .dev/data/dumps/e2e-$$/*.sql.gz | wc -l)" = 1 ] || fail "retention should keep one dump"
(cd ".dev/data/dumps/e2e-$$" && sha256sum -c ./*.sha256)
[ "$(json '.containers | length > 0')" = true ] || fail "no containers listed"

step "Make an encrypted drive"
./dev.sh drive add "$SAFE" SAFE blank >/dev/null
api GET /drives/candidates; want 200
CAND="$(jqc -c ".[] | select(.model == \"Simulated $SAFE\")" <<<"$BODY")"
ID="$(jqc -r .id <<<"$CAND")" CONFIRM="$(jqc -r .confirm <<<"$CAND")"
api POST /drives/format "{\"id\":\"$ID\",\"confirm\":\"no\",\"name\":\"$SAFE\",\"password\":\"$PASSWORD\"}"; want 400
api POST /drives/format "{\"id\":\"$ID\",\"confirm\":\"$CONFIRM\",\"name\":\"$SAFE\",\"password\":\"$PASSWORD\"}"; want 200
KEY="$(json .key)" SAFE_UUID="$(json .uuid)"
api POST /drives/trust-encrypted "{\"uuid\":\"$SAFE_UUID\",\"name\":\"$SAFE\",\"key\":\"$KEY\",\"mode\":\"stored\",\"password\":\"$PASSWORD\"}"; want 200
plan="$(printf 'version: 1\nname: Safe\ntarget: {trusted_drives: [%s]}\nsteps:\n  - {name: Other, type: copy, source: %s/other, dest: Other}\n  - {name: Verify, type: verify, sample_files: 5}\n' "$SAFE" "$DATA_DIR" | jqc -Rs '{yaml: .}')"
api PUT "/plans/$SAFE" "$plan"; want 200
run_plan "$SAFE"
api POST /drives/eject "{\"uuid\":\"$SAFE_UUID\"}"; want 200
sleep 3
./dev.sh drive plug "$SAFE" >/dev/null
run_plan "$SAFE" # the stored key unlocks it
[ -f ".dev/drives/plugged/$SAFE/data/Other/misc.txt" ] || fail "no backup on the encrypted drive"
grep -rq -- "$KEY" ".dev/drives/plugged/$SAFE/data" .dev/data/config/runs && fail "the key leaked into a log"
api GET "/audit?q=$KEY"; want 200
[ "$(json length)" = 0 ] || fail "the key is in the audit log"

step "Export, and import into a fresh panel"
api POST /config/export "{\"password\":\"$PASSWORD\",\"passphrase\":\"end to end passphrase\"}"; want 200
EXPORT="$(json .file)"
docker compose -f docker-compose.dev.yml run -d --no-deps --name "$FRESH" \
  -e PANEL_LISTEN=:8080 -e PANEL_DATA_DIR=/tmp/f/panel -e PLANS_DIR=/tmp/f/plans -e TEMPLATES_DIR=/tmp/f/templates -e SCHEDULES_DIR=/tmp/f/schedules panel >/dev/null
fresh() { # METHOD PATH [JSON-on-stdin]
  docker exec -i "$FRESH" curl -sS -b /tmp/f.jar -c /tmp/f.jar -X "$1" -H 'X-Backup-Panel: 1' -H 'Content-Type: application/json' ${3:+--data-binary @-} "http://localhost:8080/api$2"
}
for _ in $(seq 1 180); do docker exec "$FRESH" curl -fsS http://localhost:8080/api/session >/dev/null 2>&1 && break; sleep 1; done
echo '{"username":"newadmin","password":"a different password"}' | fresh POST /setup json >/dev/null
printf '{"file":"%s","passphrase":"end to end passphrase","password":"a different password"}' "$EXPORT" | fresh POST /config/import json | jqc -e '.items | length > 3' >/dev/null || fail "import"
fresh GET /plans | jqc -e "[.[].id] | index(\"$SAFE\") != null" >/dev/null || fail "plans not restored"
fresh GET /dumps | jqc -e ".yaml | contains(\"e2e-$$\")" >/dev/null || fail "schedule not restored"
echo "{\"username\":\"admin\",\"password\":\"$PASSWORD\"}" | fresh POST /login json | jqc -e '. == {}' >/dev/null || fail "old user cannot sign in"

printf '\nPASS\n'
