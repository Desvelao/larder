# History and audit

**History** lists runs with their drive, who started them, file counts and log,
which you can download. It shows the newest 200 first; **Older runs** loads the
next 200. The drive also keeps a manifest and log of its runs under
`.larder/`; an interrupted run may leave none.

The server keeps a record and log of every run and restore job in
`/srv/data/config/runs/` and `config/jobs/` and never removes them; delete old
files there if they ever take too much space. The runner lists the newest 2000 of
each.

**Audit** (administrators) lists sign-ins, including failed ones, and every
change, whether done or refused. Filter it or **Download CSV**. The panel cannot
edit or remove entries.

Anyone on the network can make requests that are refused, such as wrong
passwords. So that they cannot fill the disk, at most 30 per address and 300 in
all are recorded each hour; the last one says that more are left out. Sign-ins
that succeed and everything signed-in users do are always recorded, and nothing
is ever removed. **Download CSV** holds every matching entry.

