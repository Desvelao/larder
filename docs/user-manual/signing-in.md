# Signing in

On a new panel, the first visitor creates the admin account. Usernames use
letters, digits, dot, dash and underscore (up to 32); passwords need at least 10
characters.

**Keep me signed in on this device** keeps the session until it has been unused
for 30 days; without it, 12 hours. After several failed attempts the panel makes
your address wait a few minutes. An account that keeps failing from several
addresses has to wait too. A successful sign-in does not clear earlier failures.

Sensitive changes, such as trusting a drive, ask for your password again. To
change your own password, click your name at the top right to open **Account**.

**Forgot your password?** Ask an administrator to reset it under **Settings**.
If no administrator can sign in, whoever runs the server can make a new one; see
[INSTALL.md](../../deploy/INSTALL.md#troubleshooting).

## Roles

| | Administrator | Operator |
| --- | --- | --- |
| Status, plans, history, logs, health | yes | yes |
| Start and stop backups, dry run, eject | yes | yes |
| Restore tests, run a scheduled dump now | yes | yes |
| Own password, own browsers | yes | yes |
| Plans, templates, dump schedule | yes | no |
| Trust, encrypt, unlock and change drives | yes | no |
| Browse a drive and restore files | yes | no |
| Users and their passwords, networks, other sessions, audit log, export and import | yes | no |

