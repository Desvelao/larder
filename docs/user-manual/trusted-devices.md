# Trusted devices

## Trust a drive

Prepare the drive on a computer first (ext4 or exFAT). Then plug it into the
server, open **Trusted devices**, enter a name (lower-case letters, digits and
dashes) under "New drive detected", choose **Trust this drive** and enter your
password. Trusting changes nothing on the drive. To back up to it, add the name
to a plan's `trusted_drives`.

Choosing a file system:

| File system | Note |
| --- | --- |
| ext4 | Recommended for Linux. Supports snapshots and symbolic links |
| exFAT | Opens on most computers. No snapshots |
| NTFS, btrfs, xfs | Support snapshots |
| FAT32 | Cannot hold files over 4 GB. No snapshots |

A drive that reports it is failing can be trusted only after you tick that you
accept the risk. "Health unknown" is common: many USB adapters hide the health
data.

## Manage drives

The **Backup drives** table shows each drive's UUID, size, plans, last backup,
location, reminder period and status. Administrators can:

- **Rename** a drive. Plans using the old name stop validating until edited.
- **Remove** it from the list. Its files are not touched. For an encrypted drive
  whose key is stored on the server, the stored key is deleted too: only the
  recovery key will open it afterwards.
- **Eject** a connected drive.

## Recommended drive setup

A backup kept in the same place as the server can be lost together with it.
Things that can destroy the server and every drive next to it at once:

- **Fire**, or the heat and smoke damage that comes with it;
- **Flood or a water leak**: a burst pipe, a leaking roof, a washing machine;
- **Theft or burglary**: a thief takes the server and the drive plugged into it;
- **A power surge or lightning strike** through the mains or network cables;
- **Ransomware or malware**, which can reach any drive that is connected;
- **An accident**: a dropped drive, a spilled drink, a mistaken format on
  another computer.

A copy at another address survives all of these. So:

- **Minimum: two drives.** One **local** drive, kept with the server and backed
  up often, holds the newest copy. One **offsite** drive, kept at another
  address, survives a disaster at home.
- **Better: three drives.** Two of them swap places, so a copy is away even while
  you bring one back to refresh it.
- **Offsite means another building**, such as a relative's or friend's home, your
  workplace or a safe-deposit box. Another room or the garage shares the same
  fire, flood and burglary.
- **Encrypt the offsite drive** ([see below](#encrypted-drives)): it is out of
  your hands, and a lost drive then reveals nothing.
- **Unplug drives after a backup.** A disconnected drive is safe from ransomware
  and power surges. Plug-and-go can eject the drive when the backup is done.
- **For a drive plugged in rarely**, add
  [scheduled database dumps](health.md#scheduled-database-dumps) so each backup
  carries a restore point for every day in between.
- **Test now and then** with a [restore test](restore.md#restore-test): a backup
  you have never restored is unproven.

An example routine: back up to the local drive every week. Once a month, bring
the offsite drive back, back it up (a [plug-and-go](plans.md#plug-and-go) plan
can start the backup when you plug it in) and take it away again. The default
reminders, 30 days for a local drive and 90 days for an offsite one, fit this
routine.

## Rotation and reminders

Each trusted drive can have a location:

| Location | Meaning |
| --- | --- |
| **Local** | Kept with the server and plugged in often. It usually holds the newest copy |
| **Offsite** | Kept at another address and brought back now and then to refresh it |
| Not recorded | The default. Rotation reminders mostly ignore it |

Under **Drive rotation**, record each move (**Took it offsite**,
**Brought it back**). The panel then:

- asks you to swap when the offsite copy is overdue;
- warns when every drive is local;
- asks whether a connected "offsite" drive is back again, and offers to mark it
  as local.

A drive is overdue 30 days after its last successful backup, or 90 days if it is
offsite. Change this per drive in **Remind after**; `0` never reminds, empty uses
the default.

The location only drives these reminders; it changes nothing about how a drive
is backed up. Older versions called a local drive "home"; such entries are
read as local and saved as local on the next change.

## Encrypted drives

Optional, for example for the offsite drive.

> This **erases** the drive. It is accepted only if it is blank, or has a single
> file system containing no files. It is refused if it is already trusted, has
> several partitions, an empty partition table, existing encryption, btrfs, or files
> left by macOS. A drive with no format the server recognises is read first, and
> refused if it holds any data: it may be VeraCrypt or a damaged drive.

1. Under **Make an encrypted drive**, choose **Look for drives**, then the drive.
2. Enter a name, type the confirmation text shown, choose **Erase and encrypt…**
   and enter your password. Keep the drive plugged in.
3. **Print or save the recovery key.** It is shown once, and reloading the page
   loses it. Without it the files cannot be recovered. It is the drive's only
   key: you cannot choose your own passphrase.
4. Choose how the drive unlocks, then **Trust this drive**:

| Unlock | Effect |
| --- | --- |
| By itself | The key is kept on the server (`/srv/data/config/keys/`, root only, never copied by a plan). One-click and plug-and-go backups work. Protects a lost drive, not one taken with the server |
| By typing the key | Nothing is kept. An administrator enters the key after each connection. Plug-and-go cannot start it |

If the panel encrypted a drive that it no longer knows, it appears as "Encrypted
drive detected": enter the recovery key to trust it again.

## Browsers

Lists signed-in browsers; **Revoke** signs one out.

