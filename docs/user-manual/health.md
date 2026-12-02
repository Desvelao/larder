# Health

- **Disk space on the server**, with a warning below 10% free.
- **Scheduled database dumps**, with their state, log and **Run now**.
- **Containers** and their state.

## Scheduled database dumps

Dumps to the server's own disk, independent of any drive.

### Scheduled dumps or dump steps?

A database can be dumped in two ways, and they cover different gaps:

- A **dump step** in a plan (`postgres_dump`, `mysql_dump`, `sqlite_snapshot`)
  runs only during a backup, so only when a trusted drive is plugged in. It
  writes to that drive.
- A **scheduled dump** runs on the server's clock and needs no drive. It writes to
  `/srv/data/dumps/<name>/` on the server's own disk.

| | Dump step in a plan | Scheduled dump |
| --- | --- | --- |
| Runs | When the plan runs | Daily or weekly, at a set time |
| Written to | The drive | The server's disk, `/srv/data/dumps/` |
| Needs a drive | Yes | No |
| Restore points | One per backup | One per scheduled time, between backups too |
| Survives the server's disk failing | Yes | Only once copied to a drive |
| `retention` prunes | Old dumps on the drive | Old dumps on the server |
| Set up in | The plan | **Health → Edit the schedule** |

**Which to use:**

- **Dump step only.** Enough if you back up often, or the database changes
  little.
- **Scheduled dump, plus a `copy` of `/srv/data/dumps` in a plan.** Use this when
  drives are plugged in rarely, for example a monthly offsite drive, and you want
  a restore point for every day in between. That helps you undo a bad app
  upgrade, a corrupted database or an accidental deletion without going back to
  the last backup. Each backup then carries every dump that the schedule's
  retention kept:

  ```yaml
  - { name: Database dumps, type: copy, source: /srv/data/dumps, dest: dumps }
  ```

  `copy` never deletes, so dumps pruned on the server stay on the drive.
- **Both.** The step adds a dump taken at the moment of the backup, alongside the
  scheduled history.

### Setting up the schedule

Nothing is scheduled until an administrator writes a schedule under
**Health → Edit the schedule** (saved as `/srv/data/config/schedules/dumps.yaml`):

```yaml
dumps:
  - name: immich              # also the folder under /srv/data/dumps/
    type: postgres_dump       # or mysql_dump, sqlite_snapshot (with source:)
    container: immich_postgres
    database: immich
    every: day                # or monday … sunday
    at: "03:00"               # the server's time zone
    retention: { keep_last: 7 }
```

Credentials come from the database container's environment (`POSTGRES_USER`,
`POSTGRES_PASSWORD`, `MARIADB_`/`MYSQL_` `ROOT_PASSWORD`, `USER`, `PASSWORD`), or
from files named by their `_FILE` variants; see
[Plans](plans.md#step-types). A database on the host is named with
`server: <name>` instead of `container:`; see
[Databases on the host](plans.md#databases-on-the-host).

**Stop** ends a running dump, and one that takes more than 6 hours is stopped by
itself, so that it cannot block backups.

Docker cannot stop a command it runs inside a container. After a stop, the
runner waits up to 10 seconds for `pg_dump` (or `mysqldump`) to end; if it is
still busy, for example waiting for a lock, it keeps running in the database
container until it ends or next writes output, and the run's error says so.
Restart that container if it holds the database up.

A dump waits for a running backup. One missed while the server was off runs once
at the next start. Old dumps are pruned only after a new one succeeds.

These dumps are on the same disk as your data. To put them on a drive, add a
`copy` step for `/srv/data/dumps` to a plan; see
[Scheduled dumps or dump steps?](#scheduled-dumps-or-dump-steps).

