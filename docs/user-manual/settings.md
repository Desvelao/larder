# Settings

**Settings** holds the settings of the server and is shown to administrators
only. Your own password and installing the app are under [Account](account.md).

| Section | Notes |
| --- | --- |
| Users | Add, delete, change role. The last administrator cannot be demoted |
| Reset a forgotten password | Sets a new password for another user, signs them out everywhere. Recorded in the audit log |
| Home network | Networks allowed to open the panel, such as `192.168.1.0/24`. Only private networks are accepted. Once saved, they replace `LAN_SUBNETS` of the installation |
| Export and import | See below |

## Export and import

**Export** downloads one file, encrypted with a passphrase of at least 12
characters (Argon2id and AES-256-GCM), holding plans, templates, the dump schedule, trusted drives, stored
drive keys, allowed networks and users. Backup history and custom step types are
**not** included. Keep the file and passphrase away from the server.

To rebuild a server: install it, create an administrator, then **Import** the
file. **Preview** shows what would change. Files with the same name are replaced
(the old version is kept); drives and users are only added. Plans, templates
and the dump schedule are checked first: one that is not valid is skipped, with
the reason in **Note**. A folder or container missing on this server only adds a
note, and a drive the same file brings is fine. Check each plan afterwards.
