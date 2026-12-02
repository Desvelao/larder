# Custom step types

Add your own kinds of backup step as folders in `/srv/data/config/step-types/`
(`.dev/data/config/step-types/` in development), each with a `step.yaml` and its
scripts. [examples/step-types/](../examples/step-types/) has one of each kind; copy
the ones you want. The development and demo stacks copy them for you.

> **Scripts run inside the runner, as root, with the Docker socket and the disk
> devices.** They can delete, format or change anything on the server, so none of
> the promises under [Safety](user-manual/safety.md) apply to them. Whoever can write to the
> step types folder controls the server. Install only scripts you have read.

The web panel cannot see or change this folder. It can only pick an installed
type in a plan and fill in its parameters.

```yaml
version: 1
title: Archive a folder
description: Packs a folder into one compressed archive   # optional
kind: file                # file, folder or action
network: false            # optional, see below
timeout: 2h               # optional; actions default to 3m, others have none
params:                   # optional
  - {name: folder, label: Folder on the server, type: folder, required: true}
  - {name: name, label: Archive name, type: text, default: archive}
output: {name: "${name}", ext: .tar.gz}   # file only
run: backup.sh
estimate: estimate.sh     # optional, file and folder only
# undo: undo.sh           # optional, action only
```

In a plan, with the folder's name after `custom:`:

```yaml
- name: Documents archive
  type: custom:folder-archive
  dest: Archives/
  params: {folder: /srv/data/documents, name: documents}
  retention: {keep_last: 5}
```

| Kind | Plan keys | What happens |
| --- | --- | --- |
| `file` | `dest`, `params`, `retention` | The script writes one file to `$SB_OUTPUT`. The runner names it `name-YYYYMMDD-HHMMSS.ext` and adds a `.sha256`; verify and retention work as for dumps. A failed script leaves no file |
| `folder` | `dest`, `params` | The script looks after `$SB_DEST` itself. No other step of the plan may write into, above or below it, and verify does not check it |
| `action` | `params` | `run` acts now. `undo` runs when the run ends, however it ends, also after a restart of the runner. A failed action ends the run |

Parameter types are `text`, `number`, `container`, `database`, `folder` and
`file`, with the same optional rules as template fields (`pattern`, `options`,
`min`, `max`, ...). Folders and files must exist under `/srv/data`; the backup
system's own containers are refused. `${param}` in the output name must name a
parameter that is required or has a default.

## Writing the scripts

- They are run directly (start with `#!/bin/sh` or `#!/bin/bash`, `chmod +x`),
  in the step type's folder. The runner image has `sh`, `bash`, `curl`, `jq` and
  `rsync`; for anything else see
  [Tools the runner does not have](#tools-the-runner-does-not-have).
- Input arrives only in environment variables: `SB_PARAM_<NAME>` for each
  parameter that has a value (optional ones may be unset), `SB_OUTPUT` or
  `SB_DEST`, `SB_DATA_DIR`, `SB_SOURCE_DIRS`, `SB_STEP`, `SB_RUN_ID`, `SB_STATE_DIR` (private to
  the step and kept until its undo has run), `DOCKER_SOCKET`, `PATH`, `TZ`,
  `LANG` and a temporary `HOME`. Quote them, and never pass them to `eval`.
- Lines on standard output may report back: `::progress <bytes done>`,
  `::file <current file>`, `::added <n>`, `::updated <n>`, `::bytes <n>`,
  `::detail <text>`. Everything else goes to the run log (long or very many
  lines are cut).
- A non-zero exit fails the step. Stopping, unplugging or a timeout sends
  `SIGTERM` to the script and its children, and kills them 10 seconds later.
  Nothing a script starts is left running.
- `estimate` runs for dry runs and before each backup, with `SB_DRY_RUN=1` and no
  `SB_RUN_ID`. It reports `::bytes`, `::note` and, for folders, `::added` and
  `::updated`. **It must not write anything**; the runner cannot enforce that. It
  has 2 minutes.
- `undo` must be safe to run twice and after a `run` that stopped half way. It
  has 3 minutes. If it fails, the run fails with a message naming the step.

## Tools the runner does not have

Add the packages to
[deploy/custom-runner/Dockerfile](../deploy/custom-runner/Dockerfile), which builds
on the normal runner image:

```dockerfile
ARG BASE=larder-runner
FROM ${BASE}
RUN apk add --no-cache zstd
```

Then start the stack with the override that uses yours
([deploy/compose.custom-runner.yml](../deploy/compose.custom-runner.yml)). It builds
on the runner image `compose.yml` names (`IMAGE_REPO`, `LARDER_VERSION` in
`.env`):

```sh
cd /opt/larder/deploy
docker compose -f compose.yml -f compose.custom-runner.yml build --pull runner
docker compose -f compose.yml -f compose.custom-runner.yml up -d
```

If you build the runner from source instead of using the published image, run
`docker compose build runner` first and leave out `--pull`. Repeat the commands
to upgrade, and include the override in every later `up`, or the normal runner
comes back. With a network too, add `-f compose.network.yml`. The full upgrade
sequence is in [INSTALL.md](../deploy/INSTALL.md#upgrading).

With the native packages, custom step scripts run with the server's own tools:
install what they need with the system package manager.

Keep your Dockerfile safe when you update the repository copy.

## Rules for the folder

The runner refuses a step type if its folder, any file in it, or the step types
folder is writable by its group or by everyone, is a link, or does not belong to
root (in development, or to the runner's user). Problems are listed in the plan
editor. Keep passwords and tokens in a file in the type's folder (`chmod 600`),
not in plan parameters, which everyone using the panel can read.

Step types are **not** part of configuration export; back them up separately. A
plan that uses one is invalid where it is not installed.

## Network

The runner has no network. A type with `network: true` is refused until you start
the stack with the extra file, which removes that isolation for the whole runner:

```sh
docker compose -f compose.yml -f compose.network.yml up -d
```

With the package or the tarball, the same is a systemd drop-in instead; see
[Server commands](../deploy/INSTALL.md#server-commands).
