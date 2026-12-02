# User manual

How to use the panel day to day. To install it, from a `.deb` or `.rpm` package,
the release tarball or Docker Compose, see the [quickstart](../quickstart.md) or
[INSTALL.md](../../deploy/INSTALL.md). Paths in this manual use the default data
folder, `/srv/data`.

Everything in this manual happens in the browser and is the same for every
installation method. The few commands run on the server itself, such as resetting
a forgotten password, depend on the method; they are listed in
[Server commands](../../deploy/INSTALL.md#server-commands).

## Contents

| Page | Covers |
| --- | --- |
| [Signing in](signing-in.md) | The first account, sessions and roles |
| [Backup](backup.md) | The drive card, running a backup and its result |
| [Trusted devices](trusted-devices.md) | Drives, recommended setup, rotation, encryption, browsers |
| [Plans](plans.md) | Editing plans, keys, step types, retention, snapshots, plug-and-go |
| [Templates](templates.md) | Creating plans from a form |
| [Restore](restore.md) | Restore tests and restoring files |
| [Health](health.md) | Disk space, containers, scheduled database dumps |
| [History and audit](history-and-audit.md) | Past runs and the audit log |
| [Account](account.md) | Your password, installing the app |
| [Settings](settings.md) | Users, networks, export and import (administrators) |
| [Safety](safety.md) | What the system will and will not do |
| [Troubleshooting](troubleshooting.md) | Common problems |

## Basics

| Term | Meaning |
| --- | --- |
| **Trusted drive** | A USB drive an administrator has approved, recognised by its file-system UUID and given a name |
| **Plan** | A YAML file listing what to back up, to which drives, in which order |
| **Step** | One action of a plan: copy a folder, dump a database, verify, and so on |
| **Run** | One execution of a plan. Only one run happens at a time |
| **Dry run** | A preview of what a run would write. Nothing is written |
| **Scheduled dump** | A database dump the server makes on its own timetable, to its own disk; see [Health](health.md#scheduled-dumps-or-dump-steps) |

The panel works only on your home network. Reminders appear only in the panel;
nothing is emailed or pushed.

