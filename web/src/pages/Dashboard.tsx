import { useEffect, useState } from "react";
import { api, message, useAction, useLoad } from "../api";
import { AutoNotes, plugAndGoText, Reminders } from "../automation";
import { Changes, totals } from "../changes";
import { bytes, count, dateTime, day, daysSince, duration, runSeconds, time } from "../format";
import { runToShow, situation, type DriveSituation } from "../state";
import type { Estimate, PlanSummary, Run, Status, Step } from "../types";
import { Unlock } from "../encryption";
import { downloadURL, ErrorText, HealthPill, HealthWarning, Icon, Note, RunPill, useAdmin } from "../ui";
import { Complete, Running } from "./Run";

function stored(key: string) {
  return {
    get: () => { try { return localStorage.getItem(key) ?? ""; } catch { return ""; } },
    set: (v: string) => { try { localStorage.setItem(key, v); } catch { /* private mode */ } },
  };
}
const dismissedStore = stored("dismissedRun");
const planStore = stored("plan");

export function Dashboard({ status, reload }: { status?: Status; reload: () => Promise<void> }) {
  const [dismissed, setDismissed] = useState(dismissedStore.get);
  if (!status) return <main><p className="muted">Loading…</p></main>;
  const run = runToShow(status, dismissed);
  if (run?.status === "running") return <Running run={run} reload={reload} />;
  if (run) {
    return <Complete run={run} status={status} reload={reload}
      onClose={() => { dismissedStore.set(run.id); setDismissed(run.id); }} />;
  }
  return <Ready status={status} reload={reload} />;
}

const stepPath = (s: Step) => {
  if (s.type === "verify") return `${s.sample_files} random files`;
  const from = s.source ?? (s.database ? `${s.server ? `server ${s.server}` : s.container}/${s.database}` : s.container ?? s.type);
  return s.dest ? `${from} → ${s.dest}/` : from;
};

function Ready({ status, reload }: { status: Status; reload: () => Promise<void> }) {
  const admin = useAdmin();
  const plans = useLoad<PlanSummary[]>("/plans", 15000);
  const history = useLoad<Run[]>("/runs?limit=5");
  const [chosen, setChosen] = useState(planStore.get);
  const plan = plans.data?.find((p) => p.id === chosen) ?? plans.data?.[0];
  const sit = situation(status, plan);
  const start = useAction();
  const eject = useAction();

  // Ask for a size estimate once per plan and drive.
  const locked = sit.kind === "ready" && !!sit.drive.locked;
  const key = sit.kind === "ready" && !locked && plan?.validation.valid ? `${plan.id}|${sit.drive.uuid}` : "";
  const [estimate, setEstimate] = useState<{ key: string; data?: Estimate; error?: string }>({ key: "" });
  const [preview, setPreview] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const jobRunning = status.job?.status === "running";
  useEffect(() => {
    // A restore or test keeps the drive busy; asked again when it has ended.
    if (!key || jobRunning) return;
    let stale = false;
    setEstimate({ key });
    api<Estimate>("POST", `/plans/${key.split("|")[0]}/dryrun`)
      .then((data) => { if (!stale) setEstimate({ key, data }); })
      .catch((e) => { if (!stale) setEstimate({ key, error: message(e) }); });
    return () => { stale = true; };
  }, [key, refresh, jobRunning]);
  const est = estimate.key === key ? estimate.data : undefined;
  const failed = estimate.key === key ? estimate.error : undefined;
  const again = () => setRefresh((n) => n + 1);
  const noSpace = !!est && !est.driveError && !est.fits;
  const canStart = sit.kind === "ready" && !locked && !!plan?.validation.valid && !noSpace && !sit.drive.error && !sit.drive.readOnly && !jobRunning;
  const check = sit.kind === "ready" ? status.restoreChecks[sit.drive.uuid] : undefined;
  const changes = est && !est.driveError ? totals(est.steps) : undefined;
  const previous = history.data?.find((r) => r.planId === plan?.id && r.status === "completed");

  const startButton = (
    <button type="button" className="primary big" disabled={!canStart || start.busy}
      onClick={() => void start.run(async () => {
        await api("POST", "/runs", { plan: plan!.id, drive: sit.kind === "ready" ? sit.drive.trustedName : "" });
        await reload();
      })}>
      <Icon name="backup" size={22} />Back up to USB
    </button>
  );
  const ejectButton = (uuid: string, label = "Safely eject") => (
    <button type="button" className="tall" disabled={eject.busy || jobRunning}
      onClick={() => void eject.run(async () => { await api("POST", "/drives/eject", { uuid }); await reload(); })}>
      <Icon name="eject" />{eject.busy ? "Ejecting…" : label}
    </button>
  );

  return (
    <main>
      <Reminders status={status} reload={reload} />
      <div className="columns stretch">
        <section className={`card hero grow ${sit.kind === "unknown" || sit.kind === "not-in-plan" ? "warn" : ""}`}>
          <DriveHeading sit={sit} plan={plan} />
          {sit.kind === "ready" && !locked && <DriveDetails sit={sit} est={est} estimating={!!key && !est && !failed && !jobRunning} />}
          {sit.kind === "ready" && locked && (admin
            ? <Unlock drive={sit.drive} reload={reload} />
            : <Note kind="warn" icon="lock">This drive is locked. Ask an administrator to unlock it.</Note>)}
          {sit.kind === "unknown" && <UnknownDrive status={status} sit={sit} plan={plan} />}
          {plan && !plan.validation.valid && (
            <Note kind="bad" icon="warn">
              The plan “{plan.name}” is not valid, so it cannot run: {plan.validation.errors[0]?.message}. <a href={`#/plan/${plan.id}`}>{admin ? "Fix the plan" : "View the plan"}</a>
            </Note>
          )}
          <AutoNotes status={status} />
          {sit.kind === "ready" && sit.drive.error && <Note kind="bad" icon="warn">{sit.drive.error}</Note>}
          {(sit.kind === "ready" || sit.kind === "unknown" || sit.kind === "not-in-plan") && <HealthWarning health={sit.drive.health} />}
          {jobRunning && <Note kind="warn">A restore or restore test is running. A backup can start when it has finished. <a href="#/restore">Watch it</a></Note>}
          {check?.last?.result === "failed" && <Note kind="bad" icon="warn">The last restore test of this drive failed. <a href="#/restore">See why</a></Note>}
          {check?.due && check.last?.result !== "failed" && !jobRunning && (
            <Note kind="warn" icon="warn">Monthly restore test due: check that this drive’s backup can be restored. <a href="#/restore">Run a restore test</a></Note>
          )}
          {noSpace && est && (
            <Note kind="bad" icon="cross"><strong>Not enough space.</strong> Needs about {bytes(est.neededBytes)} plus {bytes(est.minFreeAfter)} kept free,
              only {bytes(est.freeBytes)} free. Free up space on the drive or use a larger one. Nothing was copied.</Note>
          )}
          {est?.steps.filter((s) => s.note).map((s) => <Note key={s.name} kind="warn">{s.name}: {s.note}</Note>)}
          {key && failed && (
            <Note kind="warn" icon="warn">
              The size of this backup could not be estimated: {failed}{" "}
              <button type="button" className="link" disabled={jobRunning} onClick={again}>Check again</button>
            </Note>
          )}
          {est?.driveError && (
            <Note kind="warn" icon="warn">
              The drive could not be checked for this backup: {est.driveError}{" "}
              <button type="button" className="link" disabled={jobRunning} onClick={again}>Check again</button>
            </Note>
          )}
          {changes && (
            <div className="between">
              <span><strong>{count(changes.added)}</strong> to add · <strong>{count(changes.updated)}</strong> to update · {changes && est?.steps.some((s) => s.removals?.length)
                ? `${count(est.steps.reduce((n, s) => n + (s.removals?.length ?? 0), 0))} old dump(s) to delete`
                : "nothing deleted"}</span>
              <span className="row">
                <button type="button" className="link" onClick={again}>Check again</button>
                <button type="button" className="link" aria-expanded={preview} onClick={() => setPreview(!preview)}>{preview ? "Hide changes" : "Preview changes"}</button>
              </span>
            </div>
          )}
          {preview && est && changes && <Changes estimate={est} />}
          <ErrorText text={start.error || eject.error} />
          <div className="row">
            {sit.kind !== "ejected" && startButton}
            {sit.kind === "ready" && ejectButton(sit.drive.uuid)}
            {(sit.kind === "unknown" || sit.kind === "not-in-plan") && ejectButton(sit.drive.uuid, "Eject this drive")}
            {sit.kind === "ready" && previous && <span className="muted small">Last time it took {duration(runSeconds(previous))}</span>}
            {sit.kind === "unknown" && <span className="muted small">Backups only run on a verified drive.</span>}
          </div>
          <Note icon="shield">
            {plan?.validation.plan?.steps.some((s) => s.retention)
              ? "One-way copy. The only files this plan deletes are old database dumps, as its retention rules say. Nothing is formatted."
              : "One-way copy. Files already on the drive are never deleted, overwritten with older versions, or formatted."}
          </Note>
        </section>

        <div className="side stack">
          <LastBackup run={status.lastSuccess} />
          <section className="card">
            <div className="between"><h2 className="label">Backup plan</h2>{plan && <a className="small" href={`#/plan/${plan.id}`}>{admin ? "Edit plan" : "View plan"}</a>}</div>
            <ErrorText text={plans.error} />
            {plans.data?.length === 0 && <p className="muted">There are no plans yet.{admin && <> <a href="#/plan">Create one</a>.</>}</p>}
            {plan && (
              <>
                <label className="field"><span className="small muted">Plan to run</span>
                  <select value={plan.id} onChange={(e) => { planStore.set(e.target.value); setChosen(e.target.value); }}>
                    {plans.data!.map((p) => (
                      <option key={p.id} value={p.id}>{p.name} · {p.validation.valid ? `${p.validation.plan?.steps.length} steps` : "invalid"}</option>
                    ))}
                  </select>
                </label>
                {plugAndGoText(plan.validation.plan) && <Note icon="plug"><strong>Plug-and-go.</strong> {plugAndGoText(plan.validation.plan)}</Note>}
                <ol className="numbered">
                  {plan.validation.plan?.steps.map((s, i) => (
                    <li key={i}>
                      <span className="n">{i + 1}</span>
                      <div className="body">
                        <div className="between" style={{ flexWrap: "nowrap" }}><strong>{s.name}</strong><span className="type">{s.type}</span></div>
                        <div className="mono muted break small">{stepPath(s)}</div>
                      </div>
                    </li>
                  ))}
                </ol>
              </>
            )}
          </section>
        </div>
      </div>

      <section className="card">
        <div className="between"><h2>Recent backups</h2><a className="small" href="#/history">See all history</a></div>
        <RunTable runs={history.data} />
      </section>
    </main>
  );
}

function DriveHeading({ sit, plan }: { sit: DriveSituation; plan?: PlanSummary }) {
  const wanted = plan?.validation.plan?.target.trusted_drives?.join(" or ") || "a trusted drive";
  const view = ((): { icon: string; tone: string; title: string; text: string } => {
    switch (sit.kind) {
      case "ready":
        return { icon: "usbOk", tone: "", title: "Backup drive ready",
          text: `USB drive “${sit.drive.label || sit.drive.trustedName}” is connected and on your trusted devices list.` };
      case "unknown":
        return { icon: "warn", tone: "warn", title: "Backup blocked: unknown drive",
          text: "A USB drive is connected, but it isn’t on your trusted devices list. Nothing has been written to it." };
      case "not-in-plan":
        return { icon: "warn", tone: "warn", title: "This drive is not in the plan",
          text: `The connected drive is trusted, but this plan only writes to ${wanted}. Choose another plan or add the drive’s name to this one.` };
      case "ejected":
        return { icon: "plug", tone: "", title: `Safe to unplug ${sit.ejected.label}`,
          text: "The drive has been flushed, unmounted and powered off." };
      case "none":
        return { icon: "usb", tone: "", title: "No drive connected",
          text: `Plug in ${wanted}. This page updates by itself within a few seconds.` };
    }
  })();
  return (
    <div className="title">
      <div className={`badge ${view.tone}`}><Icon name={view.icon} size={30} /></div>
      <div className="text"><h1>{view.title}</h1><p>{view.text}</p></div>
      {sit.kind === "ready" && <span className="row"><HealthPill health={sit.drive.health} /><span className="pill"><Icon name="check" size={14} />Verified</span></span>}
    </div>
  );
}

function DriveDetails({ sit, est, estimating }: { sit: Extract<DriveSituation, { kind: "ready" }>; est?: Estimate; estimating: boolean }) {
  const d = sit.drive;
  const total = d.totalBytes || d.sizeBytes;
  const free = d.freeBytes ?? 0;
  const used = Math.max(total - free, 0);
  const pct = (n: number) => `${total ? Math.min(100, (100 * n) / total) : 0}%`;
  // Without a look at the drive there is no size to show.
  const sized = est && !est.driveError ? est : undefined;
  const need = sized?.neededBytes ?? 0;
  return (
    <>
      <dl className="facts">
        <div><dt>Drive UUID</dt><dd className="mono break">{d.uuid}</dd></div>
        <div><dt>Mounted at</dt><dd className="mono break">{d.mountPoint || "—"}</dd></div>
        <div><dt>File system</dt><dd>{d.filesystem} · {d.readOnly ? "read-only" : "read/write"}</dd></div>
      </dl>
      {!d.error && (
        <div className="stack" style={{ gap: 10 }}>
          <div className="between">
            <strong>{bytes(free)} free of {bytes(total)}</strong>
            <span className="muted small">{estimating ? "Estimating this backup…" : sized ? `This backup needs about ${bytes(need)}` : ""}</span>
          </div>
          <div className="bar" role="img" aria-label={`${Math.round((100 * used) / (total || 1))}% of the drive used`}>
            <div style={{ width: pct(used) }} /><div className="next" style={{ width: pct(need) }} />
          </div>
          <div className="legend"><span><i />Used {bytes(used)}</span>{sized && <span><i className="next" />Next backup ~{bytes(need)}</span>}</div>
        </div>
      )}
    </>
  );
}

function UnknownDrive({ status, sit, plan }: { status: Status; sit: Extract<DriveSituation, { kind: "unknown" }>; plan?: PlanSummary }) {
  const admin = useAdmin();
  const name = plan?.validation.plan?.target.trusted_drives?.[0];
  const trusted = status.trusted.find((t) => t.name === name);
  const d = sit.drive;
  const rows: [string, string, string][] = [
    ["Label", trusted?.label ?? "—", d.label || "—"],
    ["UUID", trusted?.uuid ?? "—", d.uuid],
    ["Size", trusted ? bytes(trusted.sizeBytes) : "—", bytes(d.sizeBytes)],
    ["File system", trusted?.filesystem ?? "—", d.filesystem],
  ];
  return (
    <>
      <div className="table">
        <table style={{ minWidth: 480 }}>
          <thead><tr><th /><th scope="col">Plan’s trusted drive</th><th scope="col">Connected now</th></tr></thead>
          <tbody>{rows.map(([k, a, b]) => (
            <tr key={k}><th scope="row" className="muted">{k}</th><td className="break">{a}</td><td className="break"><strong>{b}</strong></td></tr>
          ))}</tbody>
        </table>
      </div>
      <Note>
        <strong>Want to back up to this drive?</strong> Mark it as trusted, then add its name to a plan’s <code>trusted_drives</code>.
        Trusting it changes nothing on it. {admin ? <a href="#/devices">Trust this drive…</a> : "Only an administrator can do that."}
      </Note>
    </>
  );
}

function LastBackup({ run }: { run: Run | null }) {
  const days = run ? daysSince(run.startedAt) : 0;
  return (
    <section className="card" style={{ gap: 10 }}>
      <h2 className="label">Last successful backup</h2>
      {!run ? <p className="muted">No backup has completed yet.</p> : (
        <>
          <p style={{ fontSize: 30, fontWeight: 700 }}>{day(run.startedAt)}</p>
          <p>{time(run.startedAt)} · took {duration(runSeconds(run))} · {count(run.filesAdded)} files added</p>
          <p className="pill grey" style={{ alignSelf: "flex-start" }}>
            {days === 0 ? "Today" : days === 1 ? "Yesterday" : `${days} days ago`} · <code>{run.driveName}</code>
          </p>
        </>
      )}
    </section>
  );
}

export function RunTable({ runs }: { runs?: Run[] }) {
  if (!runs) return <p className="muted">Loading…</p>;
  if (!runs.length) return <p className="muted">No backups yet.</p>;
  return (
    <div className="table">
      <table>
        <thead><tr><th scope="col">Date</th><th scope="col">Plan · drive</th><th scope="col">Result</th><th scope="col">Files added</th><th scope="col">Duration</th><th scope="col"><span className="sr">Log</span></th></tr></thead>
        <tbody>
          {runs.map((r) => (
            <tr key={r.id}>
              <td>{dateTime(r.startedAt)}</td>
              <td>{r.planName} · <code>{r.driveName}</code></td>
              <td><RunPill status={r.status} reason={r.reason} /></td>
              <td>{count(r.filesAdded)}</td>
              <td>{r.finishedAt ? duration(runSeconds(r)) : "—"}</td>
              <td className="actions"><a href={`#/history/${r.id}`}>View log</a> · <a href={downloadURL(r.id)}>Download</a></td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
