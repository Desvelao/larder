# Templates

A template is a plan with blanks, to create similar plans from a form.
Administrators manage them under **Templates**; the files are in
`/srv/data/config/templates/`. None are built in. The
[examples](../../examples/templates/) cover Immich, Nextcloud, Paperless-ngx and a
plain folder.

- **Use one:** **Plan → + New plan → Use template**, fill in the form, **Create
  plan**, review and save.
- **Make one:** **Templates → + New template**, or **Save as template** in the
  plan editor. Saving asks for your password.
- Changing a template does not change plans already made from it.
- **Rename** and **Delete** work as for plans: they ask for your password, and a
  deleted template's content is kept among its earlier versions. Plans made from
  it are not affected.

## Format

A template is YAML: a list of form fields and a normal plan, with `${field_id}`
where the values go.

```yaml
template: 1
name: Plain folder
description: Copies one folder
fields:
  - { id: drive, label: Backup drive, type: drive }
  - { id: source, label: Folder on the server, type: folder, default: documents }
  - { id: sample, label: Files to verify, type: number, default: 100, min: 1 }
plan:                     # a normal plan, with ${field_id} where values differ
  version: 1
  name: Folder backup
  target:
    trusted_drives:
      - ${drive}          # inside [ ] write ["${drive}"]
  steps:
    - name: Files
      type: copy
      source: ${source}
      dest: Files/
    - name: Verify
      type: verify
      sample_files: ${sample}   # unquoted, so that it stays a number
```

Checking or saving a template checks its plan's structure: unknown step types
or keys, missing keys, values that are never valid and hook order. Values with
`${...}`, drives, containers, whether folders exist and custom step types are
checked when a plan is made. Every value is checked by the runner before a plan
is made. All fields are required.

| Type | Always checked | Optional rules |
| --- | --- | --- |
| `text` | up to 255 characters, no line breaks | `pattern`, `options`, `min_length`, `max_length` |
| `number` | whole number | `min`, `max`, `options` |
| `drive` | a trusted drive | `pattern`, `options` |
| `container` | exists and is not the backup system | `pattern`, `options` |
| `database` | a valid database name | `pattern`, `options`, `min_length`, `max_length` |
| `folder` | an existing folder under `/srv/data` | `pattern`, `options` |

`pattern` is a regular expression (RE2) that must match the whole value;
`message` replaces the error text of a broken rule. A `folder` or `file` default
without a leading `/` (`documents`) is inside the data folder, so a template keeps
working when `DATA_DIR` is not `/srv/data`; values typed into the form are always
full paths.

