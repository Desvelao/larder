import { api, useAction } from "../api";
import { AutoNotes } from "../automation";
import { bytes, count, duration, runSeconds, time } from "../format";
import type { Run, RunStep, Status } from "../types";
import { downloadURL, ErrorText, Icon, Note, RunLog } from "../ui";

const stateIcon: Record<string, [string, string]> = {
  done: ["checkCircle", "Done"], running: ["running", "In progress"], pending: ["waiting", "Waiting"],
  failed: ["cross", "Failed"], skipped: ["waiting", "Skipped"],
};

function stepDetail(s: RunStep) {
  if (s.state === "running") return `${s.type} · running`;
  if (s.state === "failed") return s.error ?? "failed";
  if (s.state === "pending") return `${s.type} · waiting`;
  if (s.state === "skipped") return `${s.type} · not run`;
  return `${s.type} · ${s.detail}`;
}

function Tiles({ run }: { run: Run }) {
  const pre = run.preChecks === "done" ? "done" : run.preChecks === "failed" ? "failed" : run.status === "running" ? "running" : "skipped";
  const tiles = [
    { n: 0, title: "Pre-checks", state: pre, detail: pre === "done" ? "Trusted drive · enough free space" : pre === "failed" ? "failed" : "checking the plan, drive and space" },
    ...run.steps.map((s, i) => ({ n: i + 1, title: s.name, state: s.state, detail: stepDetail(s) })),
  ];
  return (
    <ol className="tiles">
      {tiles.map((t) => (
        <li key={t.n} className={t.state}>
          <div className="row" style={{ gap: 8, color: t.state === "failed" ? "var(--bad)" : t.state === "pending" || t.state === "skipped" ? "#9aa19d" : "var(--accent)" }}>
            <Icon name={stateIcon[t.state][0]} label={stateIcon[t.state][1]} />
            <span className="small muted">Step {t.n}</span>
          </div>
          <strong>{t.title}</strong>
          <span className="small muted">{t.detail}</span>
        </li>
      ))}
    </ol>
  );
}

export function Running({ run, reload }: { run: Run; reload: () => Promise<void> }) {
  const stop = useAction();
  const pct = Math.floor(run.percent);
  const preparing = run.preChecks === "running";
  return (
    <main>
      <section className="card hero">
        <div className="between" style={{ alignItems: "flex-start" }}>
          <div>
            <p className="muted small">{run.planName} · drive {run.driveLabel || run.driveName} · started {time(run.startedAt)}</p>
            <h1>{preparing ? "Checking…" : `Backing up… ${pct}%`}</h1>
          </div>
          <div style={{ textAlign: "right" }}>
            <p style={{ fontSize: 22, fontWeight: 600 }}>{run.etaSeconds ? `~${duration(run.etaSeconds)} left` : " "}</p>
            <p className="muted small">{bytes(run.bytesDone)} of {bytes(run.bytesTotal)}{run.speedBps > 0 && ` · ${bytes(Math.round(run.speedBps))}/s`}</p>
          </div>
        </div>
        <div className="bar" style={{ height: 14 }} role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label="Overall backup progress">
          <div style={{ width: `${run.percent}%` }} />
        </div>
        <p className="ticker">
          {preparing || !run.currentStep ? "Pre-checks" : `Step ${run.currentStep} · ${run.steps[run.currentStep - 1]?.type} · ${run.currentFile ?? ""}`}
        </p>
        <Tiles run={run} />
        <ErrorText text={stop.error} />
        <div className="row">
          <button type="button" className="danger tall" disabled={stop.busy}
            onClick={() => {
              if (window.confirm("Stop this backup? Files already copied are kept.")) {
                void stop.run(async () => { await api("POST", "/runs/stop"); await reload(); });
              }
            }}>Stop backup</button>
          <button type="button" className="tall" disabled aria-describedby="eject-why">Safely eject</button>
          <span id="eject-why" className="muted small">Eject is available when the backup finishes.</span>
        </div>
      </section>
      <div className="columns">
        <section className="card grow">
          <div className="between"><h2>Live log</h2><a className="small" href={downloadURL(run.id)}>Download full log</a></div>
          <RunLog id={run.id} live />
        </section>
        <section className="card side">
          <h2>While it runs</h2>
          <ul style={{ paddingLeft: 20, lineHeight: 1.6, color: "var(--text-2)" }}>
            <li>Keep the USB drive plugged in.</li>
            <li>You can close this page — the backup keeps going on the server.</li>
            <li>Only one backup can run at a time.</li>
            <li>{run.steps.some((s) => s.type === "container_stop" || s.type === "maintenance_on")
              ? "This plan pauses an app while it runs; it is put back even if the backup fails or is stopped."
              : "Your apps keep working; files added now are picked up next time."}</li>
            {run.steps.some((s) => s.type.startsWith("custom:")) && (
              <li>Custom steps run scripts installed on the server. Their undo scripts run even if the backup fails or is stopped.</li>
            )}
            <li>Steps come from the plan’s YAML, in order. <a href={`#/plan/${run.planId}`}>View plan</a></li>
          </ul>
        </section>
      </div>
    </main>
  );
}

const headings: Record<string, string> = {
  completed: "Backup complete", stopped: "Backup stopped", interrupted: "Backup interrupted", failed: "Backup failed",
};

export function Complete({ run, status, reload, onClose }: { run: Run; status: Status; reload: () => Promise<void>; onClose: () => void }) {
  const eject = useAction();
  const ok = run.status === "completed";
  const done = run.steps.filter((s) => s.state === "done").length;
  const connected = status.drives.some((d) => d.uuid === run.driveUuid);
  const ejected = status.ejected.some((e) => e.uuid === run.driveUuid);
  const label = run.driveLabel || run.driveName;
  const title = run.reason === "not_enough_space" ? "Not enough space" : headings[run.status];
  return (
    <main className="narrow">
      <section className="card hero" style={{ padding: 36 }}>
        <div className={`badge round ${ok ? "" : run.status === "stopped" ? "warn" : "bad"}`}><Icon name={ok ? "check" : "warn"} size={34} /></div>
        <div>
          <h1 style={{ fontSize: 30 }}>{title}</h1>
          <p style={{ marginTop: 8 }}>
            {run.planName} · {done} of {run.steps.length} steps · finished {run.finishedAt && time(run.finishedAt)} · took {duration(runSeconds(run))}{ok && " · no errors"}
          </p>
        </div>
        {run.trigger === "plug_and_go" && (
          <Note icon="plug">Started by plug-and-go when the drive was plugged in{run.ejected ? ", and ejected automatically." : "."}</Note>
        )}
        <AutoNotes status={status} />
        {run.error && <Note kind={run.status === "stopped" ? "warn" : "bad"} icon="warn">{run.error}</Note>}
        <dl className="stats">
          <div><dt>Files added</dt><dd>{count(run.filesAdded)}</dd></div>
          <div><dt>Data copied</dt><dd>{bytes(run.bytesCopied)}</dd></div>
          <div><dt>Files deleted</dt><dd>{run.filesDeleted}</dd></div>
          <div><dt>Free on drive</dt><dd>{run.freeAfter ? bytes(run.freeAfter) : "—"}</dd></div>
        </dl>
        {run.filesUpdated > 0 && <p className="muted small">{count(run.filesUpdated)} files on the drive were updated to a newer version.</p>}
        {!ok && <div style={{ width: "100%" }}><Tiles run={run} /></div>}
        {connected && (
          <div className="eject-box">
            <div><h2>Next: eject the drive</h2><p>Ejecting flushes everything to disk. Unplug only after it says it’s safe.</p></div>
            <button type="button" className="primary big" disabled={eject.busy}
              onClick={() => void eject.run(async () => { await api("POST", "/drives/eject", { uuid: run.driveUuid }); await reload(); })}>
              <Icon name="eject" />{eject.busy ? "Ejecting…" : "Safely eject"}
            </button>
          </div>
        )}
        <ErrorText text={eject.error} />
        <div style={{ width: "100%" }}>
          {ejected
            ? <Note kind="ok" icon="plug"><strong>Safe to unplug {label}.</strong> Store it somewhere away from the server.</Note>
            : connected && <Note kind="ok" icon="plug"><strong>After eject:</strong> “Safe to unplug {label}.” Store it somewhere away from the server.</Note>}
        </div>
        {run.warnings.length > 0 && <ul className="small muted" style={{ paddingLeft: 20 }}>{run.warnings.map((w) => <li key={w}>{w}</li>)}</ul>}
        <p className="small muted">The files on the drive are plain folders — you can open them on any computer. <a href={`#/history/${run.id}`}>View log</a></p>
        <button type="button" onClick={onClose}>Back to dashboard</button>
      </section>
    </main>
  );
}
