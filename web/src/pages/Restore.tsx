import { useEffect, useState } from "react";
import { api, useAction, useLoad } from "../api";
import { bytes, count, dateTime, duration, runSeconds } from "../format";
import type { Drive, Job, Listing, PlanSummary, Status } from "../types";
import { ErrorText, HealthWarning, Icon, Note, RunLog, RunPill, useAdmin } from "../ui";

export function Restore({ status, reload }: { status?: Status; reload: () => Promise<void> }) {
  const admin = useAdmin();
  const drives = status?.drives.filter((d) => d.trustedName && !d.locked) ?? [];
  const [chosen, setChosen] = useState("");
  const drive = drives.find((d) => d.uuid === chosen) ?? drives[0];
  const job = status?.job;
  const running = job?.status === "running";
  const backingUp = status?.run?.status === "running";
  // Reload the history when a job starts or ends.
  const history = useLoad<Job[]>(`/jobs${job ? `?after=${job.id}-${job.status}` : ""}`);
  const [selected, setSelected] = useState<string>();
  const detail = history.data?.find((j) => j.id === selected);

  return (
    <main>
      <div className="between" style={{ alignItems: "flex-end" }}>
        <div>
          <h1>Restore</h1>
          <p style={{ marginTop: 6, maxWidth: 720, lineHeight: 1.5 }}>Copy files from a backup drive back to the server, and check that the backup can be restored.
            Restored files go into a new folder under <code>restored/</code>; live data is never overwritten.</p>
        </div>
        {drives.length > 1 && (
          <label className="field"><span className="small muted">Drive</span>
            <select value={drive?.uuid} onChange={(e) => setChosen(e.target.value)}>
              {drives.map((d) => <option key={d.uuid} value={d.uuid}>{d.trustedName}</option>)}
            </select>
          </label>
        )}
      </div>

      {backingUp && <Note kind="warn">A backup is running. Restores and tests can start when it has finished. <a href="#/">Watch progress</a></Note>}
      {job && (running || job.id !== selected) && <JobCard job={job} reload={reload} />}

      {!status ? <p className="muted">Loading…</p> : !drive ? (
        <Note icon="usb">Plug in a trusted backup drive to browse it or test it. This page updates by itself.</Note>
      ) : (
        <>
          <HealthWarning health={drive.health} />
          <RestoreTest key={`t${drive.uuid}`} drive={drive} status={status} blocked={running || backingUp} reload={reload} />
          {admin
            ? <Browser key={`b${drive.uuid}`} drive={drive} blocked={running || backingUp} reload={reload} />
            : <Note icon="lock">Only an administrator can browse a drive and restore files.</Note>}
        </>
      )}

      <section className="card">
        <h2>Restores and tests</h2>
        <ErrorText text={history.error} />
        {history.data?.length === 0 && <p className="muted">Nothing has been restored or tested yet.</p>}
        {!!history.data?.length && (
          <div className="table"><table>
            <thead><tr><th>Date</th><th>Kind</th><th>Drive</th><th>Result</th><th>Duration</th><th><span className="sr">Details</span></th></tr></thead>
            <tbody>{history.data.map((j) => (
              <tr key={j.id}>
                <td>{dateTime(j.startedAt)}</td>
                <td>{j.kind === "restore" ? "Restore" : "Restore test"}</td>
                <td><code>{j.driveName}</code></td>
                <td><JobResult job={j} /></td>
                <td>{j.finishedAt ? duration(runSeconds(j)) : "—"}</td>
                <td className="actions"><button type="button" className="link" onClick={() => setSelected(selected === j.id ? undefined : j.id)}>{selected === j.id ? "Close" : "Details"}</button></td>
              </tr>
            ))}</tbody>
          </table></div>
        )}
        {detail && <JobDetail job={detail} />}
      </section>
    </main>
  );
}

function JobResult({ job }: { job: Job }) {
  if (job.result) return <span className={`pill ${job.result === "passed" ? "" : "bad"}`}>{job.result === "passed" ? "Passed" : "Failed"}</span>;
  return <RunPill status={job.status} />;
}

function JobDetail({ job }: { job: Job }) {
  return (
    <div className="stack" style={{ gap: 12 }}>
      {job.target && <p>Restored into <code className="break">{job.target}</code></p>}
      {job.error && <p className="error">{job.error}</p>}
      <ul className="list">
        {job.items.map((i) => (
          <li key={i.name}>
            <span style={{ color: i.skipped ? "var(--warn)" : i.passed ? "var(--accent)" : "var(--bad)", display: "flex" }}>
              <Icon name={i.skipped ? "warn" : i.passed ? "checkCircle" : "cross"} label={i.skipped ? "Not tested" : i.passed ? "Passed" : "Failed"} />
            </span>
            <div className="grow"><strong className="break">{i.name}</strong><div className="small muted break">{i.detail}</div></div>
          </li>
        ))}
      </ul>
      <RunLog id={job.id} source="jobs" live={job.status === "running"} />
    </div>
  );
}

function JobCard({ job, reload }: { job: Job; reload: () => Promise<void> }) {
  const stop = useAction();
  const running = job.status === "running";
  const name = job.kind === "restore" ? "Restore" : "Restore test";
  const title = running ? `${name} running… ${Math.floor(job.percent)}%`
    : job.result ? `Restore test ${job.result}` : `${name} ${job.status}`;
  return (
    <section className="card hero">
      {/* Read out when a job starts and ends, not with every step of its progress. */}
      <p className="sr" role="status">{running ? `${name} running` : title}</p>
      <div className="between">
        <h2 style={{ fontSize: 22 }}>{title}</h2>
        {running ? (
          <button type="button" className="danger" disabled={stop.busy}
            onClick={() => void stop.run(async () => { await api("POST", "/runs/stop"); await reload(); })}>Stop</button>
        ) : <JobResult job={job} />}
      </div>
      {running && (
        <>
          <div className="bar" style={{ height: 14 }} role="progressbar" aria-valuenow={Math.floor(job.percent)} aria-valuemin={0} aria-valuemax={100} aria-label={name}>
            <div style={{ width: `${job.percent}%` }} />
          </div>
          <p className="ticker">{job.currentFile || "Preparing…"}</p>
        </>
      )}
      {!running && job.kind === "restore" && job.status === "completed" && (
        <Note kind="ok" icon="check">{count(job.files)} file(s), {bytes(job.bytes)} restored.</Note>
      )}
      <ErrorText text={stop.error} />
      <JobDetail job={job} />
    </section>
  );
}

function RestoreTest({ drive, status, blocked, reload }: { drive: Drive; status: Status; blocked: boolean; reload: () => Promise<void> }) {
  const plans = useLoad<PlanSummary[]>("/plans");
  const usable = plans.data?.filter((p) => p.validation.plan?.target.trusted_drives?.includes(drive.trustedName!)) ?? [];
  const [chosen, setChosen] = useState("");
  const lastBackup = status.lastByDrive[drive.uuid];
  const plan = usable.find((p) => p.id === (chosen || lastBackup?.planId)) ?? usable[0];
  const [sample, setSample] = useState(50);
  const check = status.restoreChecks[drive.uuid];
  const start = useAction();
  return (
    <section className="card">
      <div className="between">
        <h2>Restore test</h2>
        {check?.last
          ? <span className="small muted">Last test {dateTime(check.last.startedAt)} · <JobResult job={check.last} /></span>
          : <span className="small muted">Never tested</span>}
      </div>
      <p>Restores a random sample of files and loads each database dump into a temporary database server, then removes it. The result is recorded.</p>
      {check?.last?.result === "failed" && <Note kind="bad" icon="warn">The last restore test of this drive <strong>failed</strong>. Check its details below and run a new backup.</Note>}
      {check?.due && <Note kind="warn" icon="warn">This drive’s monthly restore test is due.</Note>}
      <form className="inline" onSubmit={(e) => {
        e.preventDefault();
        void start.run(async () => { await api("POST", "/restore-test", { uuid: drive.uuid, plan: plan!.id, sampleFiles: sample }); await reload(); });
      }}>
        <label className="field">Plan
          <select value={plan?.id ?? ""} onChange={(e) => setChosen(e.target.value)}>
            {usable.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </label>
        <label className="field">Files to sample<input type="number" min={1} max={1000} required value={sample} onChange={(e) => setSample(Number(e.target.value))} /></label>
        <button type="submit" className="primary" disabled={blocked || !plan || start.busy}>Run restore test</button>
      </form>
      {plans.data && !plan && <p className="muted">No plan writes to {drive.trustedName}.</p>}
      <ErrorText text={start.error || plans.error} />
    </section>
  );
}

const join = (dir: string, name: string) => (dir ? `${dir}/${name}` : name);

function Browser({ drive, blocked, reload }: { drive: Drive; blocked: boolean; reload: () => Promise<void> }) {
  const [path, setPath] = useState("");
  const listing = useLoad<Listing>(`/drives/${encodeURIComponent(drive.uuid)}/files?path=${encodeURIComponent(path)}`);
  const [selected, setSelected] = useState<string[]>([]);
  const start = useAction();
  const parts = path ? path.split("/") : [];
  // A restore that finished or a new backup may have changed the drive.
  const { reload: relist } = listing;
  useEffect(() => { if (!blocked) void relist(); }, [blocked, relist]);
  const toggle = (p: string) => setSelected((s) => (s.includes(p) ? s.filter((x) => x !== p) : [...s, p]));

  return (
    <section className="card">
      <h2>Files on {drive.trustedName}</h2>
      <nav className="crumbs" aria-label="Folder">
        <button type="button" onClick={() => setPath("")}>Drive</button>
        {parts.map((p, i) => (
          <span key={i} className="crumbs">/<button type="button" onClick={() => setPath(parts.slice(0, i + 1).join("/"))}>{p}</button></span>
        ))}
      </nav>
      <ErrorText text={listing.error} />
      {!listing.data ? <p className="muted">Loading…</p> : listing.data.entries.length === 0 ? <p className="muted">This folder is empty.</p> : (
        <div className="table" style={{ maxHeight: 420, overflowY: "auto" }}><table style={{ minWidth: 520 }}>
          <thead><tr><th><span className="sr">Select</span></th><th>Name</th><th>Size</th><th>Modified</th></tr></thead>
          <tbody>{listing.data.entries.map((e) => {
            const full = join(path, e.name);
            return (
              <tr key={e.name}>
                <td style={{ width: 40 }}>{e.kind !== "other" && (
                  <input type="checkbox" aria-label={`Select ${e.name}`} checked={selected.includes(full)} onChange={() => toggle(full)} />
                )}</td>
                <td className="break">{e.kind === "folder"
                  ? <button type="button" className="entry" onClick={() => setPath(full)}>{e.name}/</button>
                  : <>{e.name}{e.kind === "other" && <span className="muted small"> (link or special file, not restorable)</span>}</>}</td>
                <td>{e.kind === "file" ? bytes(e.size) : "—"}</td>
                <td className="small">{dateTime(e.modified)}</td>
              </tr>
            );
          })}</tbody>
        </table></div>
      )}
      {listing.data?.truncated && <p className="small muted">This folder has more entries than can be shown. Restore the folder as a whole, or open the drive on a computer.</p>}
      {selected.length > 0 && <p className="small muted break">Selected: {selected.join(", ")}</p>}
      <ErrorText text={start.error} />
      <div className="row">
        <button type="button" className="primary" disabled={blocked || !selected.length || start.busy}
          onClick={() => void start.run(async () => {
            await api("POST", "/restore", { uuid: drive.uuid, paths: selected });
            setSelected([]);
            window.scrollTo(0, 0);
            await reload();
          })}>
          Restore {selected.length || ""} to the server
        </button>
        {selected.length > 0 && <button type="button" onClick={() => setSelected([])}>Clear selection</button>}
      </div>
    </section>
  );
}
