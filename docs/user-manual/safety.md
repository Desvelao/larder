# What the system will and will not do

The same rules hold whether Larder runs in Docker or from the native
packages. Natively, the runner is a root systemd service rather than a container:
it has no network and sees the system read-only except its own folders and the
drives, but it can read every file on the server. Plans still only accept sources
inside the data folder or a folder the server's owner listed in `SOURCE_DIRS`
(see [INSTALL.md](../../deploy/INSTALL.md)).

These apply to the built-in step types.

- It writes only to trusted drives named in the plan. Unknown drives are not
  mounted, except read-only to check that a drive you asked to encrypt is empty.
- It formats nothing, except a blank or empty drive you ask it to encrypt.
- The only thing it deletes on a drive is an old dump under a `retention` rule.
- A file **newer on the drive** than on the server is not replaced. The run shows
  a warning with how many were kept, and Preview changes notes them.
- Where the drive has a file and the server has a folder (or the reverse), the
  item is left alone and the step fails. This is checked just before copying: do
  not turn files into folders (or the reverse) while a backup runs, or the file
  or empty folder on the drive can be replaced.
- exFAT, FAT and NTFS drives ignore case. If a server folder holds names that
  differ only in case (`A.jpg` and `a.jpg`), only the first is copied and the
  step fails naming the others; rename them, or use an ext4 drive.
- Symbolic links are copied only to Linux file systems, and only if they stay
  inside the copied folder.

> **A newer version on the server replaces the older copy on the drive.** A file
> damaged or encrypted by malware on the server will overwrite the good copy on
> the next run. Keep a second drive that you rotate less often, or use
> [snapshots](plans.md#snapshots).

