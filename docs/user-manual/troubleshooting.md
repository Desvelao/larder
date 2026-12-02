# Troubleshooting

| Problem | Check |
| --- | --- |
| "The panel is not answering" or "Not on the home network" | You are on the home network and the server is on |
| "This panel only answers on the home network." | Your address is not in the allowed networks. If this affects every device, for example after changing the router, [reset them on the server](../../deploy/INSTALL.md#locked-out-by-the-allowed-networks) |
| Drive not shown | Only USB drives with a file-system UUID appear |
| "the same identity … Unplug one" | Two connected drives share a UUID, usually because one was cloned from the other. Neither is used until one is unplugged; give the copy a new UUID on another computer (for example `tune2fs -U random` on ext4) |
| Backup button unavailable | Read the notes on the drive card |
| Plan not valid | The listed lines: untrusted drive, missing folder or container, unknown key |
| Not enough space | Free space, use a larger drive, or lower `min_free_after` |
| A database dump fails to sign in | The container needs `POSTGRES_PASSWORD`, `MARIADB_ROOT_PASSWORD` or the like, or its `_FILE` variant; see [Plans](plans.md#step-types) |
| A `sqlite_snapshot` step cannot open the database | A database in WAL mode needs its folder writable by the runner; see [A writable folder for the runner](../../deploy/INSTALL.md#a-writable-folder-for-the-runner) |
| "may still be running in container …" after a stop | Docker cannot stop a command inside a container; it ends by itself, or restart that container |
| Restore test cannot load a database | The original database container must exist |
| Plug-and-go did not start | The note on the Backup screen says why |
| Drive health unknown | The USB adapter does not report it |

Server-side problems are covered in
[INSTALL.md](../../deploy/INSTALL.md#troubleshooting), and the commands for each
installation method in
[Server commands](../../deploy/INSTALL.md#server-commands).
