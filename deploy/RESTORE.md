# Restoring from a backup drive

A backup drive holds ordinary files; any computer can read it. With the default
plan:

```text
<drive>/
├── Documents/
├── Other/
├── Databases/app/app-YYYYMMDD-HHMMSS.sql.gz   + .sha256   (if you add a dump step)
└── .larder/<run>/manifest.json, run.log
```

A plan made from the Immich template adds `Databases/immich/` and `Photos/` (a
copy of the Immich upload folder).

**From the panel:** plug in a trusted drive, open **Restore**, tick files or
folders and choose **Restore**. They are copied into a new folder under
`/srv/data/restored/`; move them into place yourself. Database dumps can be restored
there too, but loading them is done by hand, as below. **Run restore test** on the
same page checks that a backup is restorable without touching live data.

By hand, for a new server or a full recovery, copy **from** the drive; do not edit it.

## Mounting the drive

Below, `DRIVE` is where it is mounted. On a Linux desktop, open the drive in the
file manager and use that folder, for example
`DRIVE=/media/$USER/LARDER`.

A server has no desktop and never mounts USB drives by itself, so mount it
read-only:

```sh
lsblk -f                                  # find the drive's file system, e.g. sdb1
sudo mkdir -p /mnt/backup
sudo mount -o ro /dev/sdX1 /mnt/backup
DRIVE=/mnt/backup
```

If it says the drive is already mounted (the panel mounts trusted drives), use the
folder that `findmnt /dev/sdX1` shows, or eject it in the panel and plug it in
again with the panel stopped. When you are done: `sudo umount /mnt/backup`.

## Encrypted drives

On a Linux desktop, open the drive in the file manager and enter the recovery key
**with its dashes** (capital letters). On a server, unlock it first, then mount
it:

```sh
lsblk -f                                          # find the crypto_LUKS device
sudo cryptsetup open --readonly /dev/sdX backup   # asks for the key
sudo mkdir -p /mnt/backup
sudo mount -o ro /dev/mapper/backup /mnt/backup
DRIVE=/mnt/backup
# when done: sudo umount /mnt/backup && sudo cryptsetup close backup
```

Without the recovery key, or an export holding a stored key, the files cannot be
recovered.

## Files

Copy what you need into a new folder first, so nothing live is overwritten:

```sh
rsync -rt "$DRIVE/Documents/" /srv/data/restored/Documents/
```

`/srv/data/restored/` belongs to the panel's user (`PANEL_UID`); use `sudo` if you
are someone else.

A copy step with `snapshot: true` keeps dated folders
(`Documents/YYYYMMDD-HHMMSS/`): copy from the one you want, normally the newest
without `.partial` in its name.

## Immich, on a clean setup

This is for a plan made from the Immich example template, which writes
`Databases/immich/` and `Photos/`.

Use the dump and the photos **from the same backup run** where possible, and an
Immich version at least as new as the one that made the backup.

```sh
# 1. Install as in INSTALL.md section 5, with empty UPLOAD_LOCATION and
#    DB_DATA_LOCATION, but leave out "docker compose up -d": the server must NOT
#    start yet. The folders belong to root, hence sudo.
sudo rsync -rt "$DRIVE/Photos/" /srv/data/immich/

cd /opt/larder/deploy/immich
docker compose create
docker start immich_postgres
until docker exec immich_postgres pg_isready -h 127.0.0.1 -U postgres -d immich; do sleep 2; done

# 2. Pick the newest dump and check it.
cd "$DRIVE/Databases/immich"
DUMP=$(ls immich-*.sql.gz | sort | tail -1)
sha256sum -c "$DUMP.sha256"

# 3. Load it. The sed line is required by Immich.
gunzip --stdout "$DUMP" \
 | sed "s/SELECT pg_catalog.set_config('search_path', '', false);/SELECT pg_catalog.set_config('search_path', 'public, pg_catalog', true);/g" \
 | docker exec -i immich_postgres psql --dbname=immich --username=postgres \
     --single-transaction --set ON_ERROR_STOP=on

# 4. Start everything.
cd /opt/larder/deploy/immich
docker compose up -d
```

Sign in with your old account. Thumbnails and transcoded videos were not backed
up: run **Administration → Job Queues → Generate Thumbnails** and **Transcode
Videos**.

The `thumbs/.immich` and `encoded-video/.immich` marker files are in the backup
on purpose; Immich refuses to start without them. If you wrote your own plan that
skips them, create them (`touch`) before starting.

If the database already has data, the load fails. Start over with an empty
database: stop Immich first, then remove the *new, empty* installation's
`DB_DATA_LOCATION` (never that of an installation you still use), and repeat from
step 1:

```sh
cd /opt/larder/deploy/immich
docker compose down
sudo rm -rf /srv/data/immich-db      # DB_DATA_LOCATION in .env
```

See also <https://docs.immich.app/administration/backup-and-restore>.

## Other databases

```sh
# PostgreSQL, into an existing empty database
gunzip -c app-*.sql.gz | docker exec -i <container> psql -U <user> -d <database> -v ON_ERROR_STOP=1

# MySQL / MariaDB (the dump creates the database); use "mysql" on MySQL
gunzip -c app-*.sql.gz | docker exec -i <container> mariadb -uroot -p<password>

# A server on the host (a "server:" step), with any install method
gunzip -c app-*.sql.gz | sudo -u postgres psql -d <database> -v ON_ERROR_STOP=1
gunzip -c app-*.sql.gz | sudo mariadb

# SQLite: stop the application, then copy the snapshot into place
cp app-YYYYMMDD-HHMMSS.db /srv/data/apps/myapp/app.db
rm -f /srv/data/apps/myapp/app.db-wal /srv/data/apps/myapp/app.db-shm
```

## Rebuilding the panel

With a configuration export (**Settings → Export**): install as in
[INSTALL.md](INSTALL.md), by any method (it need not be the one used before),
create an administrator, then **Settings → Import**. Without one:

Plans, templates and the trusted drive list live in `/srv/data/config`. They are not
part of the default plan; keep a copy of `/srv/data/config/plans`,
`/srv/data/config/templates`, `/srv/data/config/schedules`, `/srv/data/config/keys` (secret) and
`/srv/data/config/trusted-devices.yaml` if you want to restore them (or add a `copy`
step for `/srv/data/config/plans`).
