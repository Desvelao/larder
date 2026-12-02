# Installing on the server

For an Ubuntu Server LTS mini PC; Debian, Fedora and RHEL work the same way.
These steps are the only ones that need a terminal; daily use is entirely in the
browser.

## Choose how to install

There are three ways to install Larder. All of them use the same data
folder and behave the same in the browser; only the commands on the server
differ.

| Method | What you get | Docker needed |
| --- | --- | --- |
| [Package](#package-deb-or-rpm) (`.deb` or `.rpm`) | Two systemd services. The package manager installs what they need and upgrades them | Only for database dump, container and restore-test steps |
| [Release tarball](#release-tarball) (`.tar.gz`) | The same services, installed by a script under `/usr/local`, for distributions without a package | Same as the package |
| [Docker Compose](#docker-compose) | The panel and runner as containers, from the published images or built from source | Yes |

The package and the tarball suit a server that does not otherwise use Docker.
Docker Compose suits a server that already runs its apps (such as Immich) in
Docker.

**Downloads.** Each release has these files; pick the one for your processor
(`amd64` for most PCs, `arm64` for a Raspberry Pi or other ARM board, as shown by
`uname -m`: `x86_64` or `aarch64`):

| File | For |
| --- | --- |
| `larder_<version>_amd64.deb`, `..._arm64.deb` | Debian, Ubuntu |
| `larder-<version>-1.x86_64.rpm`, `...-1.aarch64.rpm` | Fedora, RHEL and its rebuilds |
| `larder_<version>_linux_amd64.tar.gz`, `..._linux_arm64.tar.gz` | The tarball method, and Docker Compose (it holds the `deploy/` folder) |
| `checksums.txt` | Checking the downloads |

Check a download before installing it:

```sh
sha256sum --ignore-missing -c checksums.txt
```

The Docker images are `ghcr.io/OWNER/larder-panel` and
`ghcr.io/OWNER/larder-runner`, for both processors.

**Data folder.** The data to back up and the app's configuration live in one
folder, `/srv/data`. To use another, replace that path in the commands below and
set `DATA_DIR` in your settings: `/etc/larder/larder.env` for the
package and the tarball, `deploy/.env` (and `sudo DATA_DIR=... ./install-host.sh`)
for Docker Compose. It is an absolute path of letters, digits, dots, dashes and
underscores, and the containers see it at the same path. The default plans are
adapted to it when first copied; plans, templates and scheduled dumps that
already exist are not, so edit them if you change it later.

**Other folders to back up.** Plans can also read from folders outside the data
folder that you list in `SOURCE_DIRS`, comma-separated, such as
`SOURCE_DIRS=/mnt/media,/home/me/photos`:

- Package and tarball: set it in `/etc/larder/larder.env`, then run
  `sudo larder-setup`.
- Docker Compose: set it in `deploy/.env`, add each folder to the runner's
  `volumes` in `compose.yml` read-only at the same path (`- /mnt/media:/mnt/media:ro`),
  then run `docker compose up -d`.

The panel cannot change this list; the runner reads it when it starts. A plan
source must be strictly inside one of these folders or the data folder, symbolic
links may not lead out of the folder they start in, and the drive keys folder
stays off limits.

## 1. The server and the data disk

For every method.

1. Install Ubuntu Server LTS with the OpenSSH server.
2. In your router, reserve a fixed address for the server (below: `192.168.1.10`).
3. Put the data on the SSD mounted at `/srv/data`. If it is a separate
   partition that is **already formatted and empty**, find its UUID with `lsblk -f`,
   create the mount point with `sudo mkdir -p /srv/data`, add to `/etc/fstab`:

   ```text
   UUID=<uuid>  /srv/data  ext4  defaults,noatime  0  2
   ```

   and run `sudo mount -a`. Check it with `findmnt /srv/data`. With these options
   the server stops during boot, in an emergency shell, if that disk is missing.
   Adding `nofail` lets it boot instead, but Larder and your apps would
   then run on the empty folder of the system disk: only add it if you will
   check the mount yourself.

   If `/srv/data` is on the system disk, the installation just creates the folders.
4. Set the host name if you want `https://server.local`:
   `sudo hostnamectl set-hostname server`.

## 2. Install Larder

Follow **one** of the three sections below, then go on to
[3. Open the panel](#3-open-the-panel).

### Package (.deb or .rpm)

1. Install the package. It pulls in rsync, smartmontools, udisks2, cryptsetup
   and exFAT and NTFS support (on RHEL and its rebuilds, `exfatprogs` and
   `ntfs-3g` come from EPEL):

   ```sh
   sudo apt install ./larder_<version>_amd64.deb     # Debian, Ubuntu
   sudo dnf install ./larder-<version>-1.x86_64.rpm  # Fedora, RHEL
   ```

   Nothing starts yet.

2. Edit the settings:

   ```sh
   sudo nano /etc/larder/larder.env
   ```

   | Setting | Value |
   | --- | --- |
   | `LAN_SUBNETS` | **Required.** Your home network, such as `192.168.1.0/24` |
   | `PANEL_LISTEN` | The server's address and port, such as `192.168.1.10:443`, so the panel is not reachable on other interfaces |
   | `PANEL_HOSTNAMES` | Names for the certificate, such as `server.local,192.168.1.10` |
   | `DATA_DIR` | Only if not `/srv/data` |
   | `SOURCE_DIRS` | Optional: other folders plans may back up, comma-separated |

3. Start it:

   ```sh
   sudo larder-setup
   ```

   This creates the folders in the data folder, copies the default plans and
   starts both services. Run it again after every change to the settings file.

The package installs two systemd services:

- `larder-runner` runs as root, with no network (`PrivateNetwork=yes`)
  and a read-only view of the system except `config/`, `restored/` and `dumps/`
  in the data folder and the drive mounts under `/media`.
- `larder-panel` runs as the `larder` user and can write only its
  own configuration.

Plans with database dump, container or restore-test steps also need Docker
([install it](https://docs.docker.com/engine/install/)); the runner uses it only
for those steps. Dumps of databases installed on the host itself need no Docker:
list them in `/etc/larder/databases.yaml`; see
[Databases on the host](../docs/user-manual/plans.md#databases-on-the-host). Custom step scripts use the server's own tools, so install what
they need with the package manager. The commands for daily administration are in
[Server commands](#server-commands).

### Release tarball

For distributions without a package. The result is the same as the package, but
installed under `/usr/local`, and you install the dependencies yourself.

1. Install rsync, smartmontools, udisks2 and cryptsetup with your package
   manager, and `exfatprogs` and `ntfs-3g` for exFAT and NTFS drives.
2. Unpack the tarball and run its installer:

   ```sh
   tar -xzf larder_<version>_linux_amd64.tar.gz
   cd larder_<version>_linux_amd64
   sudo ./packaging/install-native.sh
   ```

   It installs the programs, the systemd services, the udev rule, the
   `larder` user and the settings file. Keep the unpacked folder: it is
   also how you upgrade and uninstall.

3. Edit `/etc/larder/larder.env` and start it with
   `sudo larder-setup`, as in steps 2 and 3 of the
   [package](#package-deb-or-rpm).

Everything said about the package's services and the
[server commands](#server-commands) applies, with
`/usr/local/share/larder` in place of `/usr/share/larder`.

### Docker Compose

1. **Docker.** Install Docker Engine and the Compose plugin from Docker's
   repository, following <https://docs.docker.com/engine/install/ubuntu/>. Then:

   ```sh
   sudo usermod -aG docker "$USER"   # sign out and in again
   ```

2. **The files.** Unpack the release tarball to `/opt/larder`, or clone
   the repository there:

   ```sh
   sudo mkdir -p /opt/larder
   sudo tar -xzf larder_<version>_linux_amd64.tar.gz -C /opt/larder --strip-components=1
   sudo chown -R "$USER": /opt/larder
   ```

3. **Prepare the host** (Ubuntu and Debian; it uses `apt`):

   ```sh
   cd /opt/larder/deploy
   sudo ./install-host.sh
   ```

   It installs `udisks2`, exFAT/NTFS support and mDNS, adds the udev rule that
   stops USB drives being auto-mounted, creates the `/srv/data` folders, copies
   the default plans and sets their owner. It never formats or changes a disk.

4. **Start the panel:**

   ```sh
   cp .env.example .env
   nano .env                 # LAN_IP, LAN_SUBNETS, PANEL_UID/GID, DATA_DIR, SOURCE_DIRS, TZ, LARDER_VERSION
   docker compose up -d
   ```

   This pulls the published images named by `IMAGE_REPO` and
   `LARDER_VERSION`. Set `LARDER_VERSION` to a release (such as
   `1.2.3`) so that the version changes only when you change it. In a git clone
   you can build the images yourself instead: `docker compose up -d --build`.

## 3. Open the panel

Open `https://192.168.1.10` **straight away** and create the admin account: the
first person to reach a new panel claims it.

### Trust the certificate

The panel creates a private certificate authority. Download
`https://192.168.1.10/ca.crt` and install it as a trusted CA on each computer and
phone (or accept the browser warning). Before trusting it, compare it with the
copy on the server:

```sh
sudo openssl x509 -in /srv/data/config/panel/tls/ca.crt -noout -fingerprint -sha256
```

The server certificate lasts 397 days. The panel renews it by itself within 30
days of expiry, without a restart; the certificate authority you installed on
your devices stays the same.

The certificate authority may only sign home network names (`localhost`,
`*.local`, `*.lan`, `*.home.arpa`, `*.internal`), private and loopback
addresses, and the names in `PANEL_HOSTNAMES` when it was made, so its key
(`ca.key`, unencrypted beside it) cannot be used to impersonate other sites.
Keep that folder readable only by root and the panel.

#### Replacing the certificate authority

Do this if `ca.key` may have been copied, if the CA was made by a version
without these limits, or if the panel logs that a new name in `PANEL_HOSTNAMES`
is outside what the CA may sign. Stop the panel, move the old files away, and
start it again; it makes a new CA and certificate:

```sh
sudo systemctl stop larder-panel     # Docker: cd /opt/larder/deploy && docker compose stop panel
sudo mkdir /srv/data/config/panel/tls.old
sudo mv /srv/data/config/panel/tls/* /srv/data/config/panel/tls.old/
sudo systemctl start larder-panel    # Docker: docker compose start panel
```

Then, on every device, remove the old "Larder private CA" and trust the
new `ca.crt` as above (check its fingerprint again). Installed apps may need to
be reinstalled. Delete `tls.old` once every device works.

### Installing the app on phones and computers

The panel installs like an app (a PWA). Do both steps on each device, using the
same address you will keep using: the app is tied to it.

**1. Trust the certificate.** Download `https://<address>/ca.crt` (add
`:8443` or your port if it is not 443) and compare its fingerprint as above.

| Device | Add the certificate authority |
| --- | --- |
| Android | Settings → Security → Encryption & credentials → Install a certificate → CA certificate (menu names vary) |
| iPhone / iPad | Open the file in Safari and allow it; install it in Settings → General → VPN & Device Management; then enable it in Settings → General → About → Certificate Trust Settings |
| Windows | Open the file → Install certificate → Local machine → Trusted Root Certification Authorities |
| macOS | Add it to Keychain Access, then set it to "Always Trust" |
| Linux (Chrome) | `chrome://certificate-manager` → import it as a trusted authority |
| Firefox (computer) | Settings → Certificates → View certificates → Authorities → Import |

This authority can vouch for any site on devices that trust it. Its private key
stays in `/srv/data/config/panel/tls/`; protect the server accordingly.

**2. Install.** Restart the browser, open the panel (no certificate warning
should appear), then:

- Android, Chrome: menu ⋮ → **Install app** (some phones offer only "Add to Home screen").
- iPhone / iPad, Safari: Share → **Add to Home Screen**.
- Computer, Chrome or Edge: the install icon in the address bar, or **Account → Install the app** in the panel (click your name at the top right).
- Firefox on a computer does not install web apps.

## 4. First backup drive

Format the drive **on a computer** (ext4 or exFAT). The panel never formats.

1. Plug it into the server. The panel shows "unknown drive".
2. **Trusted devices** → name it `larder`, confirm with your password.
3. **Plan** → check that the default plan is valid; adjust folders if needed.
4. **Backup** → **Back up to USB**, then **Safely eject**.

To add a second (offsite) drive, trust it and add its name to `trusted_drives`.

## Server commands

The few things done on the server rather than in the browser. Docker Compose
commands run in `/opt/larder/deploy`; if you use `compose.network.yml` or
`compose.custom-runner.yml`, name the same `-f` files in every command.

| Task | Package or tarball | Docker Compose |
| --- | --- | --- |
| Status | `systemctl status larder-runner larder-panel` | `docker compose ps` |
| Logs | `journalctl -u larder-runner -u larder-panel` | `docker compose logs runner panel` |
| Restart | `sudo systemctl restart larder-runner larder-panel` | `docker compose restart` |
| Apply changed settings | `sudo larder-setup` | `docker compose up -d` |
| Reset a forgotten password | `sudo larder-admin reset-password <username>` | `docker compose run --rm panel reset-password <username>` |
| Reset the allowed networks | `sudo larder-admin reset-networks` | `docker compose run --rm panel reset-networks` |
| Give custom step types a network | `sudo install -D -m 0644 /usr/share/larder/network.conf.example /etc/systemd/system/larder-runner.service.d/network.conf`, then `sudo systemctl daemon-reload && sudo systemctl restart larder-runner` | Add `-f compose.network.yml` (see [Custom step types](../docs/custom-step-types.md#network)) |
| Let a `sqlite_snapshot` step write to its database folder | [A drop-in](#a-writable-folder-for-the-runner) | Add the folder to the runner's `volumes` in `compose.yml` |

`reset-password` prints a new random password, signs that user out everywhere
and records it in the audit log. Sign in with it and change it under
**Account** (click your name at the top right). Another administrator can do the same in the panel, under
**Settings → Reset a forgotten password**.

### A writable folder for the runner

A `sqlite_snapshot` step on a database in WAL mode needs the database's folder
writable (SQLite updates the `-shm` file even to read). With the package or the
tarball, allow it in a drop-in, for example for `/srv/data/apps/myapp`:

```sh
sudo systemctl edit larder-runner
```

```ini
[Service]
ReadWritePaths=/srv/data/apps/myapp
```

Save, then `sudo systemctl restart larder-runner`.

## Docker apps on the same server (optional)

These run in Docker whichever way Larder is installed. The files are in
`deploy/` of the release tarball or the repository.

### Portainer

```sh
cd /opt/larder/deploy/portainer
LAN_IP=192.168.1.10 docker compose up -d
```

Open `https://192.168.1.10:9443` and create its account promptly.

### Immich

```sh
cd /opt/larder/deploy/immich
cp example.env .env
nano .env                 # set TZ and a random DB_PASSWORD
docker compose up -d
```

- Open `http://192.168.1.10:2283`, create the account, and set up the mobile app
  with automatic upload.
- Keep `UPLOAD_LOCATION=/srv/data/immich` and keep `DB_DATA_LOCATION` outside it.
- The compose file is the Immich release's own. When upgrading, download the new
  one and read the Immich release notes.
- Immich publishes port 2283 on all interfaces; do not forward it on the router.
- The default plans do not back up Immich. Create a plan from the Immich example
  template (see [Plan templates](#plan-templates-optional)); its database dump
  needs Docker on the server, which the package and tarball installations use
  only for that.

## Plan templates (optional)

No templates are built in. To start from the examples, copy the ones you want and
adapt them (or write your own under **Templates** in the panel). The examples
are in `examples/templates/` of the tarball or repository, and, with the package,
in `/usr/share/larder/examples/templates/`:

```sh
sudo cp /usr/share/larder/examples/templates/immich.yaml /srv/data/config/templates/
sudo chown larder: /srv/data/config/templates/immich.yaml   # Docker: your PANEL_UID:PANEL_GID
```

See [Templates](../docs/user-manual/templates.md#format) for the format. A template
for another application needs its folders under `/srv/data`.

## Custom step types (optional)

Your own step types go in `/srv/data/config/step-types/`, one folder each. Their
scripts run as root in the runner: read them first, and keep the folder owned
by root. For one of the examples (in `examples/step-types/` of the tarball or
repository, or `/usr/share/larder/examples/step-types/` with the
package):

```sh
sudo cp -r /usr/share/larder/examples/step-types/folder-archive /srv/data/config/step-types/
sudo chown -R root:root /srv/data/config/step-types
sudo chmod -R go-w /srv/data/config/step-types
```

See [Custom step types](../docs/custom-step-types.md) for the format. Types that need
a network need it turned on: see [Server commands](#server-commands).

## Encrypted drives (optional)

Make them in the panel: **Trusted devices → Make an encrypted drive** (see
[Encrypted drives](../docs/user-manual/trusted-devices.md#encrypted-drives) for what is accepted). Try it first with a
spare drive: formatting through udisks2 has not been run on real hardware.

## Network and security

- The panel refuses clients outside the allowed networks. **Never forward its
  port on the router.**
- Package and tarball: the panel listens on `PANEL_LISTEN`; set it to the
  server's LAN address. Your firewall (`ufw`, firewalld) applies to it as usual.
- Docker Compose: the panel is published only on `LAN_IP`. Docker publishes
  ports around `ufw`; do not rely on `ufw` to block them.
- The runner has no network, and only the panel's group can reach its socket. It
  runs as root and can reach Docker, so it is root-equivalent either way.
- If the server gets its address late at boot, the panel cannot bind it and retries;
  a reserved address avoids this.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| "the backup runner is not reachable" | The runner's log (see [Server commands](#server-commands)). Docker Compose: `PANEL_GID` must match `.env` |
| "udisks2 is not available" | `systemctl status udisks2` |
| "mounted on the host but not visible to the runner" | Docker Compose: `findmnt -o TARGET,PROPAGATION /` must show `shared` |
| Drive not listed | Only USB drives with a file-system UUID appear: `lsblk -f` |
| Panel cannot save plans | `/srv/data/config/plans` must belong to `larder` (package, tarball) or to `PANEL_UID:PANEL_GID` (Docker Compose). Running the setup again fixes it: `sudo larder-setup` or `sudo ./install-host.sh` |
| The panel does not start (package, tarball) | `journalctl -u larder-panel`. Usually `PANEL_LISTEN` names an address the server does not have, or its port is taken |
| A `sqlite_snapshot` step fails to open the database | Make its folder writable in the runner: see [Server commands](#server-commands) |
| Every device is refused: "only answers on the home network" | See [Locked out by the allowed networks](#locked-out-by-the-allowed-networks) |
| Forgot a password | Another administrator can set a new one under **Settings → Reset a forgotten password**. Without one, reset it on the server: see [Server commands](#server-commands) |

### Locked out by the allowed networks

`LAN_SUBNETS` applies only until networks are saved under **Settings** (or
imported); from then on the saved ones are used, and editing `LAN_SUBNETS`
changes nothing. If the home network has changed, for example with a new router,
put the new one in `LAN_SUBNETS`, then apply it and remove the saved networks.

Package or tarball (in `/etc/larder/larder.env`; also fix
`PANEL_LISTEN` if the server's address changed):

```sh
sudo larder-setup
sudo larder-admin reset-networks
```

Docker Compose (in `deploy/.env`; also fix `LAN_IP` if the server's address
changed):

```sh
cd /opt/larder/deploy
docker compose up -d                       # applies .env
docker compose run --rm panel reset-networks
```

This removes only the saved networks, records that in the audit log and takes
effect at once. Save them again under **Settings** if you like.

## Upgrading

Upgrade when no backup, restore or format is running: the runner waits up to 11
minutes for one to end before it is stopped. Your plans, settings and history
are kept with every method.

### Package

Install the new package the same way as the first one:

```sh
sudo apt install ./larder_<version>_amd64.deb     # Debian, Ubuntu
sudo dnf install ./larder-<version>-1.x86_64.rpm  # Fedora, RHEL
```

The settings file is kept and running services are restarted.

### Tarball

Unpack the new tarball and run its installer, then restart the services:

```sh
tar -xzf larder_<version>_linux_amd64.tar.gz
cd larder_<version>_linux_amd64
sudo ./packaging/install-native.sh
sudo larder-setup
```

Update rsync, smartmontools and udisks2 with your package manager as usual.

### Docker Compose

1. **Get the new version.** In a git clone, `cd /opt/larder && git pull`.
   Otherwise unpack the new release tarball over the folder with the same `tar`
   and `chown` commands as when installing; it does not contain `deploy/.env`, so
   your settings are kept.
2. **Update the host setup**, which may have changed (packages such as udisks2,
   the udev rule, new folders). It is safe to run again: it keeps your plans and
   never touches a disk.

   ```sh
   cd /opt/larder/deploy
   sudo ./install-host.sh          # with DATA_DIR=... if you set it at install
   ```

3. **Get the new images and restart.** With the published images, set
   `LARDER_VERSION` in `.env` to the new release, then:

   ```sh
   docker compose pull
   docker compose up -d
   ```

   If you build from source, rebuild without the cache so that the base images
   and the packages in them (rsync, smartmontools) are fetched fresh:

   ```sh
   docker compose build --pull --no-cache
   docker compose up -d
   ```

   If you use `compose.network.yml`, name the same files in every command:

   ```sh
   docker compose -f compose.yml -f compose.network.yml pull
   docker compose -f compose.yml -f compose.network.yml up -d
   ```

   With `compose.custom-runner.yml`, rebuild your image on the new runner
   (building from source, run `docker compose build --pull --no-cache runner`
   first, and leave out `--pull` below):

   ```sh
   docker compose -f compose.yml -f compose.custom-runner.yml build --pull --no-cache runner
   docker compose -f compose.yml -f compose.custom-runner.yml up -d
   ```

4. **Check** that `docker compose ps` shows both containers running and the
   panel opens.

Installations made before the app was renamed to Larder are not upgraded
by this; install afresh.

### Switching methods

Install the new way, using the same `DATA_DIR`, after stopping the old one
(`docker compose down`, or `sudo systemctl disable --now larder-panel
larder-runner`). Plans, users, history and trusted drives are all in the
data folder and carry over. Going from Docker Compose to the package, run
`sudo larder-setup` once more after installing: it gives the panel's
folders to the `larder` user.

## Removing

The data folder, with your plans, history and trusted drive list, is never
deleted by any of these. Remove it yourself if you no longer want it.

| Method | Command |
| --- | --- |
| Package | `sudo apt remove larder` (`apt purge` also removes the settings file) or `sudo dnf remove larder` |
| Tarball | `sudo ./packaging/install-native.sh --uninstall` in the unpacked folder; `/etc/larder` is kept |
| Docker Compose | `cd /opt/larder/deploy && docker compose down`, then remove `/opt/larder` and the udev rule `/etc/udev/rules.d/99-larder.rules` |

## Acceptance checklist on real hardware

These could not be tested in the simulated development environment.

- [ ] Immich syncs photos and videos from a phone automatically.
- [ ] An untrusted drive is shown as unknown and stays unmounted (`findmnt`).
- [ ] A trusted ext4 drive and a trusted exFAT drive both mount and back up.
- [ ] Pulling the drive during a backup shows "interrupted".
- [ ] **Safely eject** powers the drive off and shows "Safe to unplug".
- [ ] After a reboot, the panel starts and detects drives without SSH.
- [ ] The files on the drive open on another computer.
- [ ] Files and the Immich database restore on a clean setup ([RESTORE.md](RESTORE.md)).
- [ ] The panel cannot be reached from outside the home network.
- [ ] A file restored from the panel appears under `/srv/data/restored/` and is editable.
- [ ] A restore test of the Immich backup passes.
- [ ] Drive health shows readings for your USB drives (or "unknown" if the adapter hides SMART).
- [ ] Plugging in a plug-and-go drive starts the backup and ends with it powered off.
- [ ] Rebooting with that drive connected starts nothing.
- [ ] A spare **blank** USB drive can be encrypted, trusted and backed up to.
- [ ] A drive with files on it is refused and its files are unchanged.
- [ ] After **Safely eject** and replugging, a stored-key drive backs up again, and a typed-key drive asks for its key.
- [ ] The encrypted drive opens on another Linux computer with the recovery key.
- [ ] A scheduled dump runs at its time, in the server's time zone.
- [ ] An exported configuration restores a fresh install.
- [ ] A `maintenance_on` step switches your Nextcloud into maintenance mode and back.
- [ ] A container stopped by a plan is running again after **Stop backup** and after restarting the runner (`docker compose restart runner`, or `sudo systemctl restart larder-runner`).
- [ ] Retention on a copy of real dumps removes exactly what Preview changes listed.
- [ ] A snapshot step on your ext4 or NTFS drive makes a second snapshot that takes little extra space.
- [ ] Package and tarball: drives mount under `/media/<label>` and back up, and a reboot starts both services.
