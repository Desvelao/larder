# Plans

Plans are files in `/srv/data/config/plans/`. Administrators edit them under
**Plan**; operators can read them and use **Dry run**.

## Edit a plan

- **Steps** is a form; **YAML** is the file itself. Both edit the same text.
  Comments are kept.
- The panel checks the plan as you type and lists errors with line numbers.
  **Save plan** is available only for a valid plan.
- **Dry run** checks the saved plan against the connected drive.
- **Versions** lists earlier versions; **Load into editor**, then save, to go
  back.
- **Rename** and **Delete** (administrators, with your password, recorded in the
  audit log) are available once changes are saved. Renaming moves the earlier
  versions along. A deleted plan no longer runs, reminds or claims a plug-and-go
  drive; its content stays in `config/plans/.versions/<name>/`, so a new plan
  saved under that name can load it back from **Versions**.
- **+ New plan** starts from a [template](templates.md) or an empty plan. It is not
  saved until you save it. The file name uses lower-case letters, digits and
  dashes.

## Example

```yaml
version: 1
name: Documents

target:
  trusted_drives: [larder, larder-offsite]
  root: /

remind_after_days: 30

checks:
  min_free_after: 5GB
  stop_on_error: true

steps:
  - name: Documents
    type: copy
    source: /srv/data/documents
    dest: Documents/
    exclude: ["*.tmp", ".Trash-*"]

  - name: Verify copies
    type: verify
    sample_files: 100
```

Every drive named must already be trusted, and every source folder and container
must exist. Unknown keys, YAML anchors and aliases are rejected.

## Plan keys

| Key | Required | Meaning |
| --- | --- | --- |
| `version` | yes | Always `1` |
| `name` | yes | Shown in the panel |
| `target.trusted_drives` | yes | Names of the drives the plan may write to |
| `target.root` | no | Folder on the drive that destinations are under; `/` is the top |
| `checks.min_free_after` | no | Space that must stay free, such as `20GB` (units B, KB, MB, GB, TB) |
| `checks.stop_on_error` | no | Stop at the first failed step (default `true`) |
| `remind_after_days` | no | Remind when the plan has not completed for this long (1–3650) |
| `plug_and_go` | no | [Start when a drive is plugged in](#plug-and-go) |
| `steps` | yes | 1 to 50 steps, run top to bottom. Names must differ |

## Step types

Every step has a `name` and a `type`. `source` is a path under the data folder,
or under one of the other folders set in `SOURCE_DIRS` on the server (the plan
editor lists them); `dest` is a relative folder on the drive.

| Type | Keys | What it does |
| --- | --- | --- |
| `copy` | `source`, `dest`, optional `exclude`, `snapshot` | One-way copy of a folder. Adds and updates; never deletes |
| `postgres_dump` | `container` or `server`, `database`, `dest`, optional `retention` | Compressed PostgreSQL dump with a checksum |
| `mysql_dump` | as above | The same for MySQL and MariaDB |
| `sqlite_snapshot` | `source` (the database file), `dest`, optional `retention` | Consistent copy of a SQLite database |
| `verify` | `sample_files` | Re-reads a sample of copied files and compares checksums. Put it last |
| `container_stop`, `container_start` | `container` | Stops a container for the steps in between |
| `maintenance_on`, `maintenance_off` | `container`, `app: nextcloud` | Maintenance mode for the steps in between |
| `custom:<id>` | `dest`, `params`, `retention`, depending on its kind | A [script installed on the server](../custom-step-types.md) |

**Database credentials** never go in a plan. They are read from the database
container's own environment:

| Step | User | Password |
| --- | --- | --- |
| `postgres_dump` | `POSTGRES_USER` (default `postgres`) | `POSTGRES_PASSWORD` |
| `mysql_dump` | `root` with `MARIADB_ROOT_PASSWORD` or `MYSQL_ROOT_PASSWORD`; otherwise `MARIADB_USER` or `MYSQL_USER` | `MARIADB_PASSWORD` or `MYSQL_PASSWORD` |

Each may instead be given as a file with its `_FILE` variant (Docker secrets,
for example `POSTGRES_PASSWORD_FILE=/run/secrets/db_password`); the file is read
inside the container. A plain variable wins over its `_FILE` variant.

### Databases on the host

A PostgreSQL, MariaDB or MySQL server installed on the server itself, not in
Docker, is dumped by naming it with `server` instead of `container`:

```yaml
- { name: App database, type: postgres_dump, server: main, database: app, dest: Databases/app/ }
```

An administrator lists these servers, as root, in
`/etc/larder/databases.yaml`. Only the runner reads it; the panel never
sees it, and plans hold only the name. The package installs an example as
`/usr/share/larder/databases.yaml.example`:

```yaml
servers:
  main:
    type: postgres            # or mysql (MariaDB and MySQL)
    socket: /run/postgresql   # Postgres: the socket folder; mysql: the socket file
    os_user: postgres         # run the dump as this system user (peer authentication)
    # user: backup            # or a database user …
    # password_file: /etc/larder/secrets/main   # … with its password (mode 600)
    # test_image: postgres:16 # for restore tests; see below
```

```sh
# Package or tarball
sudo install -m 0644 /usr/share/larder/databases.yaml.example /etc/larder/databases.yaml
sudo nano /etc/larder/databases.yaml
# Docker Compose: the same file on the host, then the mounts in compose.yml
# (see "Docker Compose" below) and: docker compose up -d runner
```

- The runner reaches the server only through its socket; it has no network.
- The dump tool is the server's own `pg_dump`, `mariadb-dump` or `mysqldump`,
  run with a fixed list of options. `pg_dump` must be the server's major version
  or newer.
- Without `user`, a `mysql` server is dumped as its `root` user, which MariaDB
  allows the system's root over the socket.
- The file and password files must belong to root and not be writable by others;
  password files must not be readable by others either. Changes apply to the next
  run, with no restart. **Health** lists the servers and whether their socket is
  there.
- Restore tests load the dump into a temporary container of `test_image`, which
  must already be on the server (`docker pull postgres:16`) and should match
  `pg_dump`'s version. Without `test_image`, or without Docker, the test checks
  that the dump is complete but does not load it.
- Scheduled dumps take `server` in the same way.

**Docker Compose**: the runner container has no database clients. Build a runner
image with them ([Tools the runner does not have](../custom-step-types.md#tools-the-runner-does-not-have),
for example `apk add postgresql16-client mariadb-client`), and uncomment the mounts
of the file, `secrets/` and the socket folders under `runner` in `compose.yml`.
Peer authentication there needs `os_user` as a number (the user's id on the
host, `id -u postgres`), as the container does not know the name.

**Dump steps run only during a backup**, so only when a drive is plugged in. For
dumps on a timetable between backups, see
[Scheduled dumps or dump steps?](health.md#scheduled-dumps-or-dump-steps).

**SQLite databases in WAL mode** (a `-wal` file beside them) can only be opened
with their folder writable by the runner; SQLite needs to create its
shared-memory file there. An administrator allows it on the server: a volume in
`deploy/compose.yml` with Docker Compose, or a systemd drop-in with the package
or tarball (see
[A writable folder for the runner](../../deploy/INSTALL.md#a-writable-folder-for-the-runner)).

**Excluding files.** `exclude` takes rsync patterns such as `*.tmp`. A pattern
may not start with `-` or `+ `, or be `!`: rsync would read it as an option or a
filter rule.

**Pausing an app.** Every stop needs a later start, and every "on" an "off". They
are undone however the run ends, including failure, stop, unplugging or a restart.
Something already stopped before the run is left that way. The backup system's own
containers cannot be targeted.

```yaml
- { name: Maintenance on, type: maintenance_on, container: nextcloud, app: nextcloud }
# ... dump and copy steps ...
- { name: Maintenance off, type: maintenance_off, container: nextcloud, app: nextcloud }
```

**Custom step types** run your own scripts with full control of the server. The
promises under [Safety](safety.md) do not apply to them.

## Retention

Without it, dumps accumulate. With it, **older dumps on the drive are deleted**.

```yaml
retention: { keep_last: 6, keep_monthly: 12, keep_yearly: 3 }
```

A dump survives if any rule keeps it: the newest `keep_last`, the newest of each
of the latest `keep_monthly` months, or of each of the latest `keep_yearly` years.
Deletion happens only after the whole run succeeds, and only for that step's own
dump files that have a `.sha256` file beside them. Preview changes lists them
first. If two plans write the same database to the same folder, the stricter rule
wins.

The old key `keep_last` on a step (outside `retention`) deletes nothing.

## Snapshots

`snapshot: true` on a copy step writes each run to `dest/YYYYMMDD-HHMMSS/`.
Unchanged files are hard links, so they take space only once.

- Needs ext4, NTFS, btrfs or xfs.
- The panel never deletes snapshots.
- Editing a file on the drive changes it in every snapshot that links it.
- A failed run leaves a `.partial` folder, which the next run reuses.
- Switching an existing folder to snapshots keeps the old files, and the first
  snapshot is a full copy.

## Plug-and-go

```yaml
plug_and_go:
  drives: [larder-offsite]   # also listed in target.trusted_drives
  eject: on_success                 # on_success (default), always or never
```

The plan starts when one of these drives is plugged in while the server is
running. It does not start for a drive already connected when the server started,
if more than one plan claims the drive, for a failing drive, or again within 5
minutes. A run you stop is never ejected. With `eject: always`, a failed backup
also ends ejected, so check the panel. To browse or restore such a drive, stop
the run first.

