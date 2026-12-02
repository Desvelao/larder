# Restore

For recovering without the panel, or loading databases, see
[RESTORE.md](../../deploy/RESTORE.md). The drive holds ordinary files that any
computer can read (an encrypted drive needs its recovery key).

## Restore test

Open **Restore** with a trusted drive connected, choose the plan and how many
files to sample, then **Run restore test**. It restores a random sample of files,
compares those unchanged since the backup with the originals, and loads the newest
dump of each database into a temporary database server that is removed
afterwards. The original database container must exist. A database on the host
is loaded into its `test_image`; without one its dump is only checked to be
complete ([Databases on the host](plans.md#databases-on-the-host)). A test is
due every 30 days.

What a test does not cover:

- **Custom file steps**: the newest file is checked against its checksum, so
  damage on the drive is found, but its contents are not loaded or opened.
- **Custom folder steps**: listed as "not tested". The step type looks after its
  own folder, so check those files by hand.
- Hooks and action steps back nothing up and are not listed.

## Restore files

Administrators only.

1. Open **Restore** and pick the drive.
2. Browse under **Files on …** and tick files or folders.
3. Choose **Restore … to the server**.

They are copied into a new folder under `/srv/data/restored/`. Live data is never
overwritten; move the files into place yourself. Symbolic links are not restored.
Database dumps are restored as files: loading them is a manual step.

Restores and tests cannot run during a backup.

