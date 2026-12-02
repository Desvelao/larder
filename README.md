# Larder

A LAN-only web panel that copies server data to trusted USB drives, driven by YAML
backup plans.

- Plans copy folders, dump PostgreSQL, MariaDB/MySQL and SQLite databases, verify
  a sample of files, keep snapshots and prune old dumps under a retention rule.
- Writes only to drives an administrator has trusted. A plan can start by itself
  when its drive is plugged in, and drives can be encrypted.
- Restores files from a drive, and restore tests check that the backups load.
- Reminders for overdue drives and plans, and for rotating a drive offsite.
- Administrator and operator roles, an audit log, and an installable web app
  that works only on the home network.

## Documentation

| Document | Contents |
| --- | --- |
| [Quickstart](docs/quickstart.md) | Try the panel, or get a first backup on a real server |
| [Install on the server](deploy/INSTALL.md) | `.deb` or `.rpm` package, release tarball, or Docker Compose |
| [User manual](docs/user-manual/README.md) | Every screen, plans, templates, drives and health |
| [Restore files and databases](deploy/RESTORE.md) | Recovering from a drive, with or without the panel |
| [Custom step types](docs/custom-step-types.md) | Your own kinds of backup step, as scripts on the server |
| [Development](docs/development.md) | Run, test and change the code |

## How it works

```text
browser ──HTTPS──▶ panel ──Unix socket, typed API──▶ runner ──▶ udisks2 (D-Bus)
                   │ no privileges                   │ no network  Docker, rsync
                   └ plans, users, history (SQLite)  └ drives, trusted list, runs
```

The panel is unprivileged. The runner is the only privileged part: it has no
network, reads each plan itself and validates it again before every run, and is
the only part that writes the trusted drive list. Both run as containers or, from
the packages and the tarball, as systemd services. Data and configuration live in
one folder, `/srv/data` unless `DATA_DIR` says otherwise.

## Safety

For the built-in steps ([custom step types](docs/custom-step-types.md) run your
own scripts, which none of this restricts):

- It writes only to trusted drives named in the plan.
- It formats nothing, except a blank or empty drive an administrator asks to
  encrypt.
- The only thing it deletes on a drive is an old dump that a `retention` rule no
  longer keeps.
- A file newer on the drive than on the server is not replaced.
- **A newer version on the server does overwrite the copy on the drive**, so a
  file damaged on the server replaces the good copy on the next run. Keep a
  second drive that is rotated less often, or use snapshots.

More in [What the system will and will not do](docs/user-manual/safety.md).

## Development

Only Docker (with Compose) and Bash are needed:

```sh
./dev.sh up                           # then open http://localhost:5173
./dev.sh drive add usb1 LARDER ext4   # plug in a simulated drive
./dev.sh test
```

See [docs/development.md](docs/development.md).

## License

MIT, see [LICENSE](LICENSE).
