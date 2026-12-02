# Quickstart

Two ways to start:

- [Try it](#try-it-with-simulated-drives): the demo, with fake drives and sample
  data. It protects nothing real.
- [Use it](#first-backup-on-a-real-server): install on a server, from a `.deb`
  or `.rpm` package, the release tarball or Docker Compose, and back up to a USB
  drive.

## Try it with simulated drives

You need Docker (with Compose), Bash and a copy of the repository. Nothing else
is installed on your machine.

> The demo gives a container the **host Docker socket**, which is root-equivalent
> access to the machine. It also serves on your LAN. Run it only on a machine and
> network you trust.

1. Start it, from the repository folder:

   ```sh
   ./dev.sh demo up
   ```

   The first start builds the images. When it finishes it prints the address,
   `https://<your LAN address>:8443`.

2. Open the address **at once** and create the admin account (the password needs
   at least 10 characters). The first visitor claims the panel. Your browser warns
   about the certificate; accept it for the demo.

3. Plug in a simulated drive:

   ```sh
   ./dev.sh demo drive add usb1 LARDER ext4
   ```

4. Open **Trusted devices**. Under "New drive detected", keep the name
   `larder` (the default plans use it), choose **Trust this drive** and
   enter your password.

5. Open **Backup**. Pick a plan, look at **Preview changes**, then choose
   **Back up to USB**.

6. When it says "Backup complete", choose **Safely eject**.

7. To try a restore, plug the drive back in, then open **Restore**:

   ```sh
   ./dev.sh demo drive plug usb1
   ```

   Run a restore test, or tick some files and restore them.

Stop the demo with `./dev.sh demo down` (data is kept) or remove it and its data
with `./dev.sh demo reset`.

## First backup on a real server

This is the short path; [INSTALL.md](../deploy/INSTALL.md) has the details of
each step.

**Before you start**

- The server has a fixed address on your network (below: `192.168.1.10`).
- Your data is under `/srv/data`, or you choose another folder with `DATA_DIR`.
  Other folders can be backed up too once listed in `SOURCE_DIRS`.
- The backup drive is already formatted (ext4 or exFAT) on a computer. The panel
  does not format drives, except to
  [encrypt a blank or empty one](user-manual/trusted-devices.md#encrypted-drives).
- You have downloaded the release file for your method and processor (`amd64`
  for most PCs, `arm64` for ARM boards; see
  [Downloads](../deploy/INSTALL.md#choose-how-to-install)) and `checksums.txt`,
  and checked them with `sha256sum --ignore-missing -c checksums.txt`.

**Install: pick one method**

All three give the same panel and use the same data folder. The package and the
tarball run as systemd services and need Docker only for database dump and
container steps; Docker Compose suits a server that already runs its apps, such
as Immich, in Docker.

*A. Package (.deb or .rpm)*

1. Install it:

   ```sh
   sudo apt install ./larder_<version>_amd64.deb     # Debian, Ubuntu
   sudo dnf install ./larder-<version>-1.x86_64.rpm  # Fedora, RHEL
   ```

2. Set at least `LAN_SUBNETS` (such as `192.168.1.0/24`) and `PANEL_LISTEN`
   (such as `192.168.1.10:443`):

   ```sh
   sudo nano /etc/larder/larder.env
   ```

3. Start it:

   ```sh
   sudo larder-setup
   ```

*B. Release tarball*

1. Install rsync, smartmontools, udisks2 and cryptsetup with your package
   manager.
2. Unpack the tarball and install:

   ```sh
   tar -xzf larder_<version>_linux_amd64.tar.gz
   cd larder_<version>_linux_amd64
   sudo ./packaging/install-native.sh
   ```

3. Edit `/etc/larder/larder.env` and start it with
   `sudo larder-setup`, as in A.

*C. Docker Compose*

1. Install Docker Engine and the Compose plugin
   ([instructions](https://docs.docker.com/engine/install/ubuntu/)).
2. Unpack the release tarball to `/opt/larder` and prepare the host. This
   installs packages and a udev rule and creates the data folders; it does not
   touch any disk.

   ```sh
   sudo mkdir -p /opt/larder
   sudo tar -xzf larder_<version>_linux_amd64.tar.gz -C /opt/larder --strip-components=1
   sudo chown -R "$USER": /opt/larder
   cd /opt/larder/deploy
   sudo ./install-host.sh
   ```

3. Configure and start it:

   ```sh
   cp .env.example .env
   nano .env        # LAN_IP, LAN_SUBNETS, PANEL_UID, PANEL_GID, DATA_DIR, TZ, LARDER_VERSION
   docker compose up -d
   ```

**Open the panel**

Open `https://192.168.1.10` **straight away** and create the admin account: the
first person to reach a new panel claims it. Then
[trust the certificate](../deploy/INSTALL.md#trust-the-certificate).

**Back up**

1. Plug the drive into the server.
2. **Trusted devices** → name it `larder` → **Trust this drive**.
3. **Plan** → check that the plan is valid. The default plans expect the folders
   `documents` and `other`; [edit one](user-manual/plans.md) to match your
   folders. For Immich or another app, start from an
   [example template](user-manual/templates.md).
4. **Backup** → choose the plan → **Preview changes** → **Back up to USB**.
5. When it completes, **Safely eject** and wait for "Safe to unplug".

**Then**

- Run a [restore test](user-manual/restore.md#restore-test). A backup you have never
  restored is unproven.
- Add a [second drive](user-manual/trusted-devices.md#recommended-drive-setup) and keep it
  at another address, safe from a fire, flood or theft at home.
- [Export the configuration](user-manual/settings.md#export-and-import) and store the file
  away from the server.
- Keep the app up to date: see [Upgrading](../deploy/INSTALL.md#upgrading) for
  your method.
