# AGENTS.md

Larder is a LAN-only web panel that copies server data to trusted USB
drives, driven by YAML backup plans. Backend in Go, web app in React and
TypeScript.

- [README.md](README.md): overview.
- [docs/](docs/README.md): user manual, custom step types and development; how
  it behaves today.

## Commands

Everything runs in Docker. **Do not install or run tooling on the host**, even if
Go or Node are available there; use `./dev.sh` or a throwaway container.

```sh
./dev.sh up                 # start the dev stack (web :5173, API :8080)
./dev.sh restart            # required after Go changes; the web app reloads itself
./dev.sh logs -f runner panel
./dev.sh down

./dev.sh test               # Go tests (with real databases), web typecheck and tests
./dev.sh lint               # gofmt, go vet, web typecheck
./dev.sh e2e                # full flow against the running stack
./dev.sh build              # production images
./dev.sh release            # tarballs, .deb, .rpm in dist/ (GoReleaser, snapshot)
./dev.sh images [--push] [version]  # production images; --push: multi-arch to IMAGE_REPO
./dev.sh docs-pdf           # rebuild docs/larder-docs.pdf

./dev.sh go <args>          # e.g. ./dev.sh go test ./internal/plan
./dev.sh npm <args>         # runs in web/

./dev.sh drive add usb1 LARDER ext4  # simulated drive
./dev.sh drive unplug usb1                 # also: plug, health, list
```

The data folder is `DATA_DIR` (default `/srv/data`). Never hardcode it in code:
defaults come from `plan.DefaultDataDir`, and the web app gets the path from the
API.

`./dev.sh e2e` needs the stack up and all simulated drives unplugged. It signs in
as `admin` / `development-password` (override with `E2E_PASSWORD`).

## Layout

| Path | Contents |
| --- | --- |
| `cmd/panel`, `cmd/runner` | The two binaries |
| `internal/plan` | Plan, template, dump schedule and step type parsing and validation |
| `internal/runner` | Engine, lock, step types, runner API server |
| `internal/runnerapi` | Typed API and client between panel and runner |
| `internal/panel` | REST API, sign-in, sessions, plan versions, TLS |
| `internal/drive` | udisks2 backend and the simulated one |
| `internal/docker` | Minimal Docker Engine API client |
| `internal/trust` | Trusted drive list |
| `internal/webui` | Embeds the built web app in the panel |
| `web/` | React app (`web/src`) |
| `plans/` | Default plans |
| `examples/` | Example templates and custom step types |
| `deploy/` | Production Compose files, udev rule, install and restore guides |
| `packaging/` | Native install: systemd units, settings file, setup, package scripts |
| `internal/version` | Release version, set with `-ldflags -X` |
| `scripts/e2e.sh` | End-to-end test |

## Architecture rules

- The panel is unprivileged. The runner is the only privileged part, and the two
  talk over a typed API on a Unix socket. No request carries a command or a file
  path.
- The runner reads each plan itself and validates it again before every run.
- Only the runner writes the trusted drive list.
- The runner has no network (`compose.network.yml` is the owner's opt-out, for
  custom step types).
- Keep the panel and built-in steps generic. No app-specific code in the panel;
  Immich is only a plan step.

## Safety rules

This software handles people's only backups. Do not weaken these without being
asked to explicitly.

- Never format, partition or wipe a drive. The one exception is an administrator
  encrypting a blank or empty drive.
- Never write to a drive that is not trusted and named in the plan (encryption of
  an empty drive happens before it is trusted).
- The only deletion on a drive is of old dumps under a step's `retention` rule.
- rsync never gets a delete option, and a newer file on the drive is not replaced.
- No shell commands from the web, the API or plan files. Docker calls use fixed
  argument lists. Custom step types are the exception: scripts the owner installs
  on the server, in a folder the panel cannot reach.
- Only one run at a time. Every request is authenticated.

## Making changes

- The app's name is defined only in `app.env` and passed to every build (see "App
  name" in docs/development.md). Use `version.Name` / `version.Slug` in Go and
  `__APP_NAME__` / `__APP_SLUG__` in the web app; never write the name in code.
- `internal/plan` decides what a valid plan is. `schema/plan.schema.json` is only
  editor help; keep it in step.
- Add a test with each new validator rejection rule.
- `web/src/types.ts` is written by hand; update it when API JSON changes.
- `web/dist/` is build output. `internal/webui/dist/index.html` is a placeholder
  that the production build replaces; leave it as is.
- Update the user manual (`docs/`) when behaviour changes; the README is only an
  overview.
- The systemd units in `packaging/systemd/` mirror `deploy/compose.yml`: a new
  writable path, mount or environment variable goes in both. Folder setup lives
  in `packaging/setup-data-dir.sh`, shared by `install-host.sh` and the packages.
- New files for the release tarball are listed in `.goreleaser.yaml`.
- End-user docs (`docs/`, `deploy/INSTALL.md`, `deploy/RESTORE.md`) cover all
  three install methods (package, tarball, Docker Compose): give each server
  command for both native and Compose. After changing them, run
  `./dev.sh docs-pdf`; a new page goes in `CHAPTERS` in `scripts/docs-pdf.py`.

## Cautions

- The dev runner and test containers get the **host Docker socket**, which is
  root-equivalent access to the machine.
- The dev stack uses the container name `immich_postgres`. Do not start it where
  a container with that name already exists.
- `.dev/` and `.demo/` hold local data. Ask before running `./dev.sh reset` or
  `./dev.sh demo reset`.
- The service worker exists only in the production build; test the installable
  app with `./dev.sh demo up`, which serves on the LAN.
