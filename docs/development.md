# Development

The backend is Go; the web app is React and TypeScript. [AGENTS.md](../AGENTS.md)
holds the rules for changing the code.

## Requirements

Docker with Compose, and Bash. **Do not install or run Go or Node tooling on the
host**; use `./dev.sh` or a throwaway container.

## Before the first start

- The runner and test containers get the **host Docker socket**, which is
  root-equivalent access to your machine.
- The stack creates a container named `immich_postgres`. Do not start it on a
  machine that already has one with that name.

## Start the stack

```sh
./dev.sh up
./dev.sh drive add usb1 LARDER ext4
```

| Service | Address | Role |
| --- | --- | --- |
| `web` | <http://localhost:5173> | Vite server with hot reload; proxies `/api` to the panel |
| `panel` | <http://localhost:8080> | REST API |
| `runner` | Unix socket in `.dev/run/` | Backups and drives; no network |
| `postgres` | container `immich_postgres` | Stand-in database |
| `deps` | | Downloads Go modules, then exits |

Open the web address, create an account (`admin` / `development-password` matches
what `e2e` expects) and trust the drive as `larder`. Ports listen on
`127.0.0.1` only, without TLS.

The first start compiles the Go code and can take a few minutes. Follow it with
`./dev.sh logs -f runner panel`.

## Commands

| Command | Does |
| --- | --- |
| `./dev.sh up` / `down` / `ps` | Start, stop, list the stack |
| `./dev.sh restart` | Restart runner and panel. **Required after Go changes** |
| `./dev.sh logs [-f] [service]` | Logs |
| `./dev.sh test` | Go tests with real databases, web typecheck and tests |
| `./dev.sh lint` | `gofmt`, `go vet`, web typecheck |
| `./dev.sh e2e` | Full flow against the running stack |
| `./dev.sh build` | Production images |
| `./dev.sh release`, `./dev.sh images` | Release files and published images; see [Releasing](#releasing) |
| `./dev.sh docs-pdf` | Rebuild `docs/larder-docs.pdf` from the Markdown. Run it after changing user documentation |
| `./dev.sh go <args>` | Go in the tools container |
| `./dev.sh npm <args>` | npm in `web/`; `npm install <package>` is how dependencies and the lockfile change. Tests and the dev stack only run `npm ci`, through `web/deps.sh` |
| `./dev.sh reset` | Delete `.dev/` (build caches are kept) |
| `./dev.sh demo …` | Production images on the LAN, see [Demo deployment](#demo-deployment) |

| Variable | Effect |
| --- | --- |
| `DATA_DIR` | Data folder as containers see it (default `/srv/data`); give it to `e2e` too |
| `PANEL_PORT`, `WEB_PORT` | Local ports (8080, 5173) |
| `COPY_BWLIMIT_KBPS` | Slow copies down to watch progress |
| `E2E_PASSWORD` | Admin password used by `e2e` |

## Simulated drives

Drives are folders in `.dev/drives/`; the data folder is `.dev/data/`. The runner
also gets `.dev/sources/` read-only at `/srv/sources`, listed in `SOURCE_DIRS`,
to test sources outside the data folder (`SOURCE_DIRS= ./dev.sh up` leaves it out).

```sh
./dev.sh drive add <id> [label] [fstype|blank] [free-bytes]
./dev.sh drive unplug <id>
./dev.sh drive plug <id>
./dev.sh drive health <id> ok|warn|fail    # shown after replugging
./dev.sh drive list
```

`blank` simulates an unformatted disk, for trying encryption (which is simulated).
With `free-bytes` omitted or `0`, the drive reports the host disk's free space.

Some states have no command: add them to a drive's `drive.json` by hand, such as
`"read_only": true`, `"partitions": 2`, `"partition_table": true` on a blank
drive, or `"fstype": "linux_raid_member"`. Two drives with the same `uuid` behave
like a cloned disk.

## Demo deployment

Runs the production images on this machine, over HTTPS on its LAN address, with
simulated drives, sample files and a stand-in database. **It protects no real
data.** For a real installation see [deploy/INSTALL.md](../deploy/INSTALL.md).

```sh
./dev.sh demo up                          # prints the address
./dev.sh demo drive add usb1 LARDER ext4  # plug in a simulated drive
./dev.sh demo drive plug usb1             # again, after ejecting it
./dev.sh demo logs -f
./dev.sh demo down                        # stop, keeping the data
./dev.sh demo reset                       # stop and delete .demo/
```

Open the address at once and create the admin account: the first visitor claims
it. `LAN_IP`, `LAN_SUBNETS` and `DEMO_PORT` override the detected values, and
`DATA_DIR` works as in development. The containers restart with the machine
until `demo down`.

## Architecture

```text
browser ──HTTPS──▶ panel ──Unix socket, typed API──▶ runner ──▶ udisks2 (D-Bus)
                   │ no privileges                   │ no network  Docker, rsync
                   └ plans, users, history (SQLite)  └ drives, trusted list, runs
```

- The **panel** is unprivileged: sign-in, plans, history and the embedded web app.
- The **runner** is the only privileged part. No request carries a command or a
  file path to execute: it reads each plan itself and validates it again before
  every run.
- Only the runner writes the trusted drive list.
- Keep the panel and built-in steps generic. App-specific behaviour belongs in
  plans, templates or step types.

### Layout

| Path | Contents |
| --- | --- |
| `cmd/panel`, `cmd/runner` | The two binaries |
| `internal/plan` | Parsing and validation of plans, templates, dump schedules and step types |
| `internal/runner` | Engine, lock, steps, hooks, restore, retention, runner API server |
| `internal/runnerapi` | Typed API and client between panel and runner |
| `internal/panel` | REST API, sign-in, sessions, audit, plan versions, TLS |
| `internal/drive` | udisks2 backend and the simulated one |
| `internal/docker` | Minimal Docker Engine API client |
| `internal/trust` | Trusted drive list |
| `internal/webui` | Embeds the built web app in the panel |
| `web/src` | React app; screens in `pages/` |
| `schema/` | JSON schema for editor help only |
| `plans/`, `examples/` | Default plans; example templates and step types |
| `deploy/`, `docker/` | Production Compose and guides; Dockerfiles |
| `scripts/e2e.sh` | End-to-end test |

### Data folder

| Path under `DATA_DIR` | Contents | Written by |
| --- | --- | --- |
| `config/plans`, `config/templates` | YAML, with earlier versions | panel |
| `config/schedules/dumps.yaml` | Dump schedule | panel |
| `config/panel/` | `panel.db`, TLS files | panel |
| `config/trusted-devices.yaml` | Trusted drives | runner |
| `config/runs`, `config/jobs` | Run, restore and test records | runner |
| `config/keys` | Stored drive keys | runner |
| `config/step-types` | Custom step types | the server's owner |
| `config/step-state`, `config/dumpstate` | State for undo and scheduled dumps | runner |
| `restored/`, `dumps/` | Restored files, scheduled dumps | runner |

Never hardcode the data folder: Go defaults come from `plan.DefaultDataDir`, and
the web app gets the path from the API.

### App name

The name is defined once, in `app.env` (`APP_NAME=Larder`). Its lower-case form
(`larder`) names files, folders, the runner socket, Docker labels, images and the
run history folder on each drive. Never write the name in code:

- Go reads `version.Name` and `version.Slug`, set with
  `-ldflags -X server-backup/internal/version.Name=...`. `./dev.sh` passes it through
  `GOFLAGS`, the Dockerfiles and GoReleaser on their build lines. A binary built
  without it stops at start-up.
- The web app reads `__APP_NAME__` and `__APP_SLUG__`, which `web/vite.config.ts` sets
  from the `APP_NAME` environment variable; `index.html` uses `%APP_NAME%` and
  `web/manifest.webmanifest` `__APP_NAME__`.
- `./dev.sh` adds the image title and source labels.

Files installed as they are (systemd units, Compose files, packaging scripts,
the udev rule, docs) spell the name out. `./dev.sh lint` checks that their names
agree with `app.env`; after a rename, change them as well.

### Process environment

Normally set by the Compose files.

| Panel variable | Default |
| --- | --- |
| `DATA_DIR` | `/srv/data` |
| `PANEL_LISTEN` | `:8443` |
| `PANEL_TLS` | on; `off` disables it |
| `PANEL_HOSTNAMES` | `server.local` (certificate names) |
| `LAN_SUBNETS` | `192.168.0.0/16` (until changed in Settings) |
| `RUNNER_SOCKET` | `/run/larder/runner.sock` |
| `PANEL_DATA_DIR`, `PLANS_DIR`, `TEMPLATES_DIR`, `SCHEDULES_DIR` | folders under `DATA_DIR/config` |

| Runner variable | Default |
| --- | --- |
| `DATA_DIR`, `RUNNER_SOCKET` | as above |
| `SOURCE_DIRS` | empty; other folders plan sources may come from, comma-separated |
| `DRIVE_BACKEND` | `udisks`; `fake` for simulated drives |
| `FAKE_DRIVES_DIR` | `/dev-drives` |
| `DOCKER_SOCKET` | `/var/run/docker.sock` |
| `SOCKET_GID` | unset; group (number or name) allowed to use the socket |
| `RESTORE_OWNER` | unset; `user:group` (numbers or names) owning restored files and dumps |
| `CONFIG_DIR`, `RESTORE_DIR`, `DUMP_DIR`, `STEP_TYPES_DIR` | derived from `DATA_DIR` |
| `STEP_TYPES_OWNER` | unset; extra user allowed to own step types (demo) |
| `COPY_BWLIMIT_KBPS` | `0` (no limit) |

## Testing

```sh
./dev.sh test
./dev.sh lint
```

`./dev.sh test` starts the stand-in PostgreSQL and MariaDB containers and leaves
them running; `./dev.sh down` stops them.

Narrower runs:

```sh
./dev.sh go test ./internal/plan
./dev.sh go test ./internal/plan -run TestName -v
./dev.sh npm ci                    # once, if web/node_modules is missing
./dev.sh npm test -- planDoc
./dev.sh npm run typecheck
```

The database tests in `internal/runner` need those containers. Run `./dev.sh test`
once before testing that package on its own.

### End to end

```sh
./dev.sh up
./dev.sh e2e
```

All simulated drives must be unplugged. It signs in as `admin` with
`development-password` (or `E2E_PASSWORD`), creating the account on a fresh
state. It covers blocking an unknown drive, backup, restore, templates, roles,
audit, a scheduled dump, an encrypted drive and configuration import.

Real hardware is not covered; see the
[acceptance checklist](../deploy/INSTALL.md#acceptance-checklist-on-real-hardware).

## Production build

```sh
./dev.sh build
```

This builds `larder-panel` (the web app is compiled and embedded) and
`larder-runner`. `web/dist/` is build output, and
`internal/webui/dist/index.html` is a placeholder the build replaces; leave it as
is.

The service worker exists only in the production build. Test the installable app
with `./dev.sh demo up`.

## Releasing

| Command | Result |
| --- | --- |
| `./dev.sh release` | Snapshot build in `dist/`: `larder_<ver>_linux_{amd64,arm64}.tar.gz`, `.deb`, `.rpm` and `checksums.txt` |
| `./dev.sh release --tagged` | The same for the git tag on `HEAD` (needs a git repository and a clean tree) |
| `./dev.sh images [version]` | Production images for this machine, tagged `larder-{panel,runner}:<version>` |
| `IMAGE_REPO=ghcr.io/<owner> ./dev.sh images --push 1.2.3` | Multi-arch images (amd64, arm64) pushed as `1.2.3`, `1.2` and `latest`, with SBOM and provenance |

`release` builds the web app, copies the tree (without `.dev`, `.demo`,
`node_modules` or `.env` files) into the release container, puts the web app in
`internal/webui/dist` there and runs [GoReleaser](https://goreleaser.com)
(pinned in `docker/release.Dockerfile`) with `.goreleaser.yaml`. The tree itself
is not changed. Files in the tarball are listed one by one in `.goreleaser.yaml`;
add new ones there.

The version comes from `-X server-backup/internal/version.Version` and is shown by
`--version` on both binaries and in their first log line. Images take it as
`--build-arg VERSION`.

`images --push` needs a buildx builder that can build for arm64: on an amd64
machine, `docker buildx create --use` and QEMU (`docker run --privileged --rm
tonistiigi/binfmt --install arm64`). Go is cross-compiled, so only the `apk add`
steps are emulated. Sign in first with `docker login ghcr.io`.

### Native packages

The `.deb` and `.rpm` (built with nFPM, from `.goreleaser.yaml`) install:

| Path | From |
| --- | --- |
| `/usr/bin/larder-{panel,runner}` | the builds |
| `/usr/lib/systemd/system/larder-{runner,panel}.service` | `packaging/systemd/` |
| `/etc/larder/larder.env` (kept on upgrade) | `packaging/larder.env` |
| `/usr/sbin/larder-setup`, `/usr/sbin/larder-admin` | `packaging/` |
| `/usr/share/larder/{plans,examples,setup-data-dir.sh}` | `plans/`, `examples/`, `packaging/` |
| `/usr/lib/udev/rules.d/99-larder.rules` | `deploy/udev/` |

`packaging/setup-data-dir.sh` creates the data folder; `deploy/install-host.sh`
uses it too, so keep folder changes there. The units name `/srv/data`;
`larder-setup` writes a drop-in for another `DATA_DIR`. The runner unit
mirrors the Compose settings: no network, everything read-only except
`config/`, `restored/`, `dumps/` and the drive mounts. Keep the two in step when
the runner needs a new writable path.

Test a package in a throwaway systemd container, with udisks2 masked and
simulated drives (`DRIVE_BACKEND=fake` in a drop-in), so that nothing in it can
see the host's disks.

### Base images

The production images (`docker/panel.Dockerfile`, `docker/runner.Dockerfile`) and
Portainer name their base image by tag **and digest**, so the same source builds
from the same images. Nothing updates them by itself, not even `--pull`: bump them
regularly, and when one has a security fix.

1. Look up the digest of the tag, for example
   `docker buildx imagetools inspect alpine:3.24` (the first `Digest:` line).
2. Put it after the `@`. Move all three images to a new Alpine release together
   (`alpine:3.N`, `node:22-alpine3.N`, `golang:1.27-alpine3.N`), and use the same
   `alpine` and `golang` lines in both Dockerfiles and in
   `docker/release.Dockerfile`, which also pins the GoReleaser version and its
   checksums. `docker/docs.Dockerfile` (the PDF) pins `debian:13` the same way.
3. Run `./dev.sh build`, then try the images with `./dev.sh demo up`.

Alpine packages (rsync, smartmontools and the rest) are not pinned: a build takes
the newest of that Alpine release. The development images follow floating tags.

## Making changes

### Safety rules

This software handles people's only backups. Do not weaken these unless asked to
explicitly.

- Never format, partition or wipe a drive. The one exception is an administrator
  encrypting a blank or empty drive.
- Never write to a drive that is not trusted and named in the plan.
- The only deletion on a drive is of old dumps under a step's `retention` rule.
- rsync never gets a delete option, and a newer file on the drive is not replaced.
- No shell commands from the web, the API or plan files. Docker calls use fixed
  argument lists. Custom step types are the exception.
- Only one run at a time. Every request is authenticated.

### Checklist

- `internal/plan` decides what a valid plan is. Add a test with each new rejection
  rule, and keep `schema/plan.schema.json` in step.
- `web/src/types.ts` is written by hand; update it when API JSON changes.
- The app's name lives only in `app.env`; see [App name](#app-name).
- Update the [user manual](user-manual/README.md) (and
  [custom step types](custom-step-types.md)) when behaviour changes; the
  [README](../README.md) is only an overview.

### Adding an API route

Panel routes are under `/api`, registered in `internal/panel`; runner routes are
under `/v1`, in `internal/runner/server.go`.

- Wrap panel routes with `s.authed` (administrators), `s.member` (any signed-in
  user) or `s.public` (no session).
- Changes made with a browser session need the `X-Backup-Panel` header and a
  matching origin.
- Requests that change something are audited. Name them in `actions` in
  `access.go`; list `POST` routes that change nothing in `readOnly`. Never pass
  secrets to `note`.
- Re-check the password with `s.confirm` before sensitive changes.
- For a new runner call, update `internal/runnerapi` and the `Runner` interface in
  `internal/panel/server.go`, including the fake used by the panel tests.

### Adding a built-in step type

Consider a [custom step type](custom-step-types.md) first: it needs no
code change. For a built-in one, update:

1. `internal/plan/plan.go` (constant and fields) and `validate.go`, with tests.
2. `schema/plan.schema.json`.
3. `internal/runner`: estimate and execution in `run.go`; `restoretest.go` if it
   writes data; `hooks.go` if it must be undone.
4. `web/src`: `types.ts`, `planDoc.ts`, `steps.tsx` and the help list in
   `pages/PlanEditor.tsx`.
5. The user manual ([Plans](user-manual/plans.md#step-types)).
