import { useEffect, useState } from "react";
import { api, ApiError, message, useAction, useLoad } from "../api";
import { bytes, dateTime, day } from "../format";
import type { DumpsDocument, DumpsCheck, DumpState, HealthReport } from "../types";
import { ConfirmPassword, ErrorText, Note, useAdmin } from "../ui";
import { confirmDiscard, useUnsaved } from "../unsaved";
import { useCheck } from "../validation";
import { YamlEditor } from "../yamlEditor";

export function Health() {
  const admin = useAdmin();
  const health = useLoad<HealthReport>("/health", 5000);
  const h = health.data;
  return (
    <main>
      <h1>Health</h1>
      <ErrorText text={health.error} />
      {!h ? <p className="muted">Loading…</p> : (
        <>
          <section className="card">
            <h2>Disk space on the server</h2>
            {h.disks.map((d) => {
              const used = d.totalBytes ? (100 * (d.totalBytes - d.freeBytes)) / d.totalBytes : 0;
              return d.error ? <p key={d.name} className="error">{d.name}: {d.error}</p> : (
                <div key={d.name} className="stack" style={{ gap: 8 }}>
                  <div className="between"><strong>{d.name} <code className="muted">{d.path}</code></strong>
                    <span>{bytes(d.freeBytes)} free of {bytes(d.totalBytes)}</span></div>
                  <div className="bar" role="img" aria-label={`${Math.round(used)}% used`}><div style={{ width: `${used}%` }} /></div>
                  {used >= 90 && <Note kind="bad" icon="warn">Less than 10% free.</Note>}
                </div>
              );
            })}
          </section>

          <section className="card">
            <h2>Scheduled database dumps</h2>
            <DumpsHelp dumpDir={h.dumpDir} />
            {h.dumpsError && <Note kind="bad" icon="warn">The schedule has an error, and the entries affected do not run: {h.dumpsError}</Note>}
            {h.dumps.length === 0 && <p className="muted">No dumps are scheduled.</p>}
            <ul className="list">
              {h.dumps.map((d) => <Dump key={d.name} dump={d} reload={health.reload} />)}
            </ul>
          </section>
          {admin && <Schedule onSaved={health.reload} />}

          {(h.databaseServers.length > 0 || h.databaseServersError) && (
            <section className="card">
              <h2>Database servers on the host</h2>
              <p className="small muted">Listed in the runner’s databases file on the server, which holds each socket and its credentials. Dump steps and scheduled dumps name them with <code>server:</code>.</p>
              <ErrorText text={h.databaseServersError} />
              <ul className="list">
                {h.databaseServers.map((d) => (
                  <li key={d.name} className="between">
                    <span><code>{d.name}</code> <span className="small muted">{d.type}</span></span>
                    {d.error ? <span className="small error">{d.error}</span> : <span className="pill">socket found</span>}
                  </li>
                ))}
              </ul>
            </section>
          )}

          <section className="card">
            <h2>Containers</h2>
            <ErrorText text={h.containersError} />
            <div className="table"><table>
              <thead><tr><th>Name</th><th>Image</th><th>State</th></tr></thead>
              <tbody>{h.containers.map((c) => (
                <tr key={c.name}>
                  <td className="mono">{c.name}</td>
                  <td className="mono small break">{c.image}</td>
                  <td>
                    <span className={`pill ${c.state !== "running" ? "grey" : c.status.includes("unhealthy") ? "bad" : ""}`}>{c.state}</span>
                    <span className="small muted"> {c.status}</span>
                  </td>
                </tr>
              ))}</tbody>
            </table></div>
          </section>
        </>
      )}
    </main>
  );
}

/** What scheduled dumps are for, next to the dump steps of a plan. */
function DumpsHelp({ dumpDir }: { dumpDir: string }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="stack" style={{ gap: 8 }}>
      <p className="small muted">
        Dumps written on the schedule below to the server’s own disk, in <code>{dumpDir}</code>. No drive is needed.{" "}
        <button type="button" className="link" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? "Hide" : "How is this different from a dump step in a plan?"}
        </button>
      </p>
      {open && (
        <div className="small stack" style={{ gap: 8 }}>
          <p>
            A <strong>dump step</strong> in a plan runs only during a backup, so only when a drive is plugged in, and writes to that drive.
            A <strong>scheduled dump</strong> runs on the server’s clock, with no drive, and writes to this server.
          </p>
          <ul>
            <li><strong>Dump step only:</strong> enough if you back up often, or the database changes little.</li>
            <li>
              <strong>Scheduled dumps as well:</strong> for drives plugged in rarely, such as a monthly offsite drive. You get a
              restore point for every day in between, to undo a bad upgrade, corruption or a deletion.
            </li>
          </ul>
          <p>
            Scheduled dumps sit on the same disk as your data. To put them on a drive, add a <code>copy</code> step
            for <code>{dumpDir}</code> to a plan. It never deletes, so dumps pruned here stay on the drive.
          </p>
        </div>
      )}
    </div>
  );
}

function Dump({ dump: d, reload }: { dump: DumpState; reload: () => Promise<void> }) {
  const [open, setOpen] = useState(false);
  const action = useAction();
  const pill = d.status === "completed" ? ["", "Succeeded"] : d.status === "failed" ? ["bad", "Failed"]
    : d.status === "running" ? ["grey", "Running"] : ["grey", "Not run yet"];
  return (
    <li>
      <div className="grow">
        <strong>{d.name}</strong> <span className={`pill ${pill[0]}`}>{pill[1]}</span>
        <div className="small muted">
          {d.database ? `${d.server ? `server ${d.server}` : d.container} / ${d.database}` : d.source} · every {d.every} at {d.at} · next {dateTime(d.nextRun)}
          {d.lastSuccess && <> · last good dump {dateTime(d.lastSuccess)}{d.size ? ` (${bytes(d.size)})` : ""}</>}
        </div>
        {d.error && <div className="small error break">{d.error}</div>}
        {open && <pre className="log">{d.log?.join("\n") || "No log."}</pre>}
        <ErrorText text={action.error} />
      </div>
      <button type="button" className="link" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? "Hide log" : "Log"}</button>
      {d.status === "running" ? (
        <button type="button" className="danger" disabled={action.busy}
          onClick={() => void action.run(async () => { await api("POST", "/runs/stop"); await reload(); })}>Stop</button>
      ) : (
        <button type="button" disabled={action.busy}
          onClick={() => void action.run(async () => { await api("POST", `/dumps/${d.name}/run`); await reload(); })}>Run now</button>
      )}
    </li>
  );
}

/** The format, with nothing about any installation. */
const example = `# Remove the "#" and adapt. Times are in the server's time zone.
# dumps:
#   - name: my-database          # also the folder its dumps are kept in
#     type: postgres_dump        # or mysql_dump
#     container: my_container    # a database in Docker, or instead:
#     # server: main             # one on the host, listed in the runner's databases.yaml,
#     #                          # which holds its socket, user and password file
#     database: my_database
#     every: day                 # or monday … sunday
#     at: "03:00"
#     retention: { keep_last: 7 }  # also keep_monthly, keep_yearly
#
#   - name: my-app
#     type: sqlite_snapshot
#     source: /full/path/under/the/data/folder/app.db
#     every: sunday
#     at: "04:00"
#     retention: { keep_last: 4 }
dumps: []
`;

function Schedule({ onSaved }: { onSaved: () => Promise<void> }) {
  const [open, setOpen] = useState(false);
  return (
    <section className="card">
      <div className="between">
        <h2>Edit the schedule</h2>
        <button type="button" aria-expanded={open} onClick={() => { if (!open || confirmDiscard()) setOpen(!open); }}>{open ? "Close" : "Edit"}</button>
      </div>
      {open && <ScheduleEditor onSaved={onSaved} />}
    </section>
  );
}

function ScheduleEditor({ onSaved }: { onSaved: () => Promise<void> }) {
  const [doc, setDoc] = useState<DumpsDocument>();
  const [text, setText] = useState("");
  const [asking, setAsking] = useState(false);
  const [error, setError] = useState("");
  const [versions, setVersions] = useState<{ id: string; replacedAt: string }[]>();
  const action = useAction();
  const { checked, setChecked, error: checkError } =
    useCheck(text, !!doc, (yaml) => api<DumpsCheck>("POST", "/dumps/validate", { yaml }));
  useEffect(() => {
    api<DumpsDocument>("GET", "/dumps").then((d) => { setDoc(d); setText(d.yaml || example); }).catch((e) => setError(message(e)));
  }, []);
  useUnsaved(!!doc && text !== (doc.yaml || example));
  if (!doc) return <ErrorText text={error} />;
  const current = checked?.text === text ? checked.result : undefined;
  const shown = current ?? checked?.result;
  return (
    <>
      <p className="small muted break"><code>{doc.path}</code>{doc.saved && ` · last saved ${day(doc.saved.at)} by ${doc.saved.user}`}</p>
      <YamlEditor label="Dump schedule YAML" title="dumps.yaml" valid={current?.valid}
        status={current ? (current.valid ? "✓ Valid" : "✕ Not valid") : "Checking…"}
        badLines={new Set(current?.errors.map((e) => e.line))} text={text} onChange={setText} />
      <ul className="small" style={{ paddingLeft: 18 }}>
        {shown?.errors.map((e, i) => <li key={i} className="error">{e.line ? `Line ${e.line}: ` : ""}{e.message}</li>)}
        {shown?.warnings.map((e, i) => <li key={`w${i}`} style={{ color: "var(--warn-text)" }}>{e.line ? `Line ${e.line}: ` : ""}{e.message}</li>)}
      </ul>
      <ErrorText text={error || action.error || checkError} />
      <div className="row">
        <button type="button" className="primary" disabled={!current?.valid || text === doc.yaml} onClick={() => setAsking(true)}>Save schedule</button>
        <button type="button" className="link" onClick={() => void action.run(async () => setVersions(await api("GET", "/dumps/versions")))}>Versions</button>
      </div>
      {versions && (versions.length === 0 ? <p className="small muted">No earlier versions yet.</p> : (
        <ul className="small" style={{ paddingLeft: 18 }}>
          {versions.map((v) => (
            <li key={v.id}>Replaced {dateTime(v.replacedAt)}
              <button type="button" className="link" onClick={() => void action.run(async () => {
                setText((await api<{ yaml: string }>("GET", `/dumps/versions/${v.id}`)).yaml);
              })}>Load into editor</button>
            </li>
          ))}
        </ul>
      ))}
      {asking && <ConfirmPassword title="Save the dump schedule?" description="The server will read these databases unattended." confirm="Save schedule"
        onClose={() => setAsking(false)} onConfirm={async (password) => {
          try {
            const d = await api<DumpsDocument>("PUT", "/dumps", { yaml: text, hash: doc.hash, password });
            setDoc(d); setVersions(undefined);
            await onSaved();
          } catch (e) {
            if (e instanceof ApiError && e.issues?.length) setChecked({ text, result: { valid: false, errors: e.issues, warnings: [] } });
            throw e;
          }
        }} />}
    </>
  );
}
