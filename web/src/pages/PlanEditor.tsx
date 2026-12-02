import { useEffect, useState } from "react";
import { api, ApiError, message, useAction, useLoad } from "../api";
import { Changes } from "../changes";
import { ErrorBoundary } from "../errorBoundary";
import { bytes, dateTime, day } from "../format";
import { templateFromPlan } from "../planDoc";
import { StepEditor } from "../steps";
import type { Estimate, PlanDocument, PlanSummary, Status, StepTypes, Validation } from "../types";
import { FileActions } from "../fileActions";
import { ErrorText, Icon, Loading, Note } from "../ui";
import { confirmDiscard, useUnsaved } from "../unsaved";
import { useCheck } from "../validation";
import { YamlEditor } from "../yamlEditor";
import { NewPlan } from "./NewPlan";
import { newTemplate } from "./Templates";

const NEW = "+new";

const stepTypeHelp = (folders: string) => [
  ["copy", `One-way rsync of a folder under ${folders}. Adds and updates files; never deletes on the drive. Optional: exclude, snapshot: true (a dated folder per run, hard linked).`],
  ["postgres_dump", "pg_dump, compressed, with checksum. Keys: container (a database in Docker) or server (one on the host, named in the runner's databases.yaml), database, dest."],
  ["mysql_dump", "Same for MySQL / MariaDB."],
  ["sqlite_snapshot", "Consistent copy of a SQLite file using its backup API. Keys: source, dest."],
  ["verify", "Re-reads a sample of copied files and compares checksums. Key: sample_files."],
  ["container_stop / container_start", "Stops a container for the steps in between. It is started again however the run ends. Key: container."],
  ["maintenance_on / maintenance_off", "Switches maintenance mode, also always switched back. Keys: container, app (nextcloud)."],
];

export function PlanEditor({ initial }: { initial?: string }) {
  const plans = useLoad<PlanSummary[]>("/plans");
  const [selected, setSelected] = useState(initial ?? "");
  useEffect(() => { if (initial) setSelected(initial); }, [initial]);
  const id = selected || plans.data?.[0]?.id || (plans.data ? NEW : "");
  const pick = (next: string) => { if (confirmDiscard()) setSelected(next); };
  const [start, setStart] = useState<{ yaml: string; fileName: string }>();
  useEffect(() => { if (id !== NEW) setStart(undefined); }, [id]);
  if (!id) return <main><ErrorText text={plans.error} /><Loading error={plans.error} retry={plans.reload} /></main>;
  if (id === NEW && !start) {
    return (
      <main style={{ gap: 20 }}>
        {!!plans.data?.length && <div><button type="button" onClick={() => setSelected(plans.data![0].id)}>Back to your plans</button></div>}
        <NewPlan onStart={(yaml, fileName) => setStart({ yaml, fileName })} />
      </main>
    );
  }
  return <Editor key={id} id={id} start={start} plans={plans.data ?? []} onPick={pick}
    onCreated={(next) => { setSelected(next); void plans.reload(); }} onSaved={plans.reload}
    onMoved={async (next) => { await plans.reload(); setSelected(next); }} />;
}

interface Props {
  id: string; start?: { yaml: string; fileName: string }; plans: PlanSummary[]; onPick: (id: string) => void;
  onCreated: (id: string) => void; onSaved: () => void;
  /** After a rename (the new file name) or a delete (""). */
  onMoved: (id: string) => Promise<void>;
}

function Editor({ id, start, plans, onPick, onCreated, onSaved, onMoved }: Props) {
  const isNew = id === NEW;
  const [doc, setDoc] = useState<PlanDocument>();
  const [text, setText] = useState(start?.yaml ?? "");
  const [fileName, setFileName] = useState(() => (start && !plans.some((p) => p.id === start.fileName) ? start.fileName : ""));
  const [view, setView] = useState<"yaml" | "steps">(isNew ? "steps" : "yaml");
  const status = useLoad<Status>("/status");
  const custom = useLoad<StepTypes>("/step-types");
  const dataDir = status.data?.dataDir || "the data folder";
  const sourceFolders = [dataDir, ...(status.data?.sourceDirs ?? [])].join(", ");
  const [loadError, setLoadError] = useState("");
  // Live validation, shortly after typing stops.
  const { checked: validation, setChecked: setValidation, error: checkError } =
    useCheck(text, isNew || !!doc, (yaml) => api<Validation>("POST", "/validate", { yaml }));
  const [estimate, setEstimate] = useState<Estimate>();
  const [versions, setVersions] = useState<{ id: string; replacedAt: string }[]>();
  const [saved, setSaved] = useState(false);
  const save = useAction();
  const dry = useAction();

  const load = async () => {
    try {
      const d = await api<PlanDocument>("GET", `/plans/${id}`);
      setDoc(d);
      setText(d.yaml);
      setValidation({ text: d.yaml, result: d.validation });
      setLoadError("");
    } catch (e) {
      setLoadError(message(e));
    }
  };
  useEffect(() => { if (!isNew) void load(); }, []); // eslint-disable-line react-hooks/exhaustive-deps

  const dirty = isNew || (!!doc && text !== doc.yaml);
  useUnsaved(dirty);

  const current = validation?.text === text ? validation.result : undefined;
  const shown = current ?? validation?.result;
  const edit = (next: string) => { setText(next); setEstimate(undefined); };
  const badLines = new Set(current?.errors.map((e) => e.line));
  const target = isNew ? fileName : id;

  const doSave = () => void save.run(async () => {
    setSaved(false);
    try {
      const d = await api<PlanDocument>("PUT", `/plans/${target}`, { yaml: text, hash: doc?.hash ?? "" });
      if (isNew) return onCreated(d.id);
      setDoc(d);
      setValidation({ text, result: d.validation });
      setVersions(undefined);
      setSaved(true);
      onSaved();
    } catch (e) {
      if (e instanceof ApiError && e.issues?.length) setValidation({ text, result: { valid: false, errors: e.issues, warnings: [] } });
      throw e;
    }
  });

  return (
    <main style={{ gap: 20 }}>
      <div className="between" style={{ alignItems: "flex-end" }}>
        <div className="row" style={{ alignItems: "flex-end" }}>
          <label className="field"><span className="small muted">Plan</span>
            <select value={id} onChange={(e) => onPick(e.target.value)} style={{ fontSize: 20, fontWeight: 700 }}>
              {plans.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              <option value={NEW}>+ New plan</option>
            </select>
          </label>
          {isNew ? (
            <label className="field"><span className="small muted">File name</span>
              <input className="mono" placeholder="documents-only" value={fileName} onChange={(e) => setFileName(e.target.value)} />
            </label>
          ) : <span className="mono muted small break">{doc?.path}</span>}
        </div>
        <div className="row">
          <button type="button" disabled={isNew || !dirty} onClick={() => { setText(doc!.yaml); setEstimate(undefined); }}>Revert</button>
          <button type="button" className="outline" disabled={isNew || dirty || dry.busy}
            title={dirty ? "Save the plan first" : "Check what a run would copy, without writing anything"}
            onClick={() => void dry.run(async () => setEstimate(await api<Estimate>("POST", `/plans/${id}/dryrun`)))}>
            {dry.busy ? "Checking…" : "Dry run"}
          </button>
          <button type="button" className="primary" disabled={!dirty || !current?.valid || !target || save.busy} onClick={doSave}>Save plan</button>
        </div>
      </div>
      <ErrorText text={loadError || save.error || dry.error || checkError} />
      {loadError && !doc && <div className="row"><button type="button" onClick={() => void load()}>Try again</button></div>}
      {saved && !dirty && <Note kind="ok">Plan saved.</Note>}
      {estimate && <DryRun estimate={estimate} />}

      <div className="row" role="group" aria-label="Editor view">
        <button type="button" className="toggle" aria-pressed={view === "steps"} onClick={() => setView("steps")}>Steps</button>
        <button type="button" className="toggle" aria-pressed={view === "yaml"} onClick={() => setView("yaml")}>YAML</button>
        <button type="button" className="link" disabled={!current?.plan} onClick={() => newTemplate(templateFromPlan(text))}>Save as template</button>
      </div>

      <div className="columns">
        {view === "yaml" ? (
          <YamlEditor label="Plan YAML" title={`${target || "new-plan"}.yaml${dirty && !isNew ? " · unsaved" : ""}`}
            valid={current?.valid} status={current ? (current.valid ? "✓ Valid" : "✕ Not valid") : "Checking…"}
            badLines={badLines} text={text} onChange={edit} />
        ) : (
          <ErrorBoundary of={text} hint="Your text is kept: fix it in the YAML view.">
            <StepEditor dataDir={status.data?.dataDir} sourceDirs={status.data?.sourceDirs} text={text} onChange={edit} drives={status.data?.trusted ?? []} custom={custom.data?.types} />
          </ErrorBoundary>
        )}

        <div className="side stack" style={{ gap: 20 }}>
          <section className="card" style={{ gap: 10 }}>
            <h2 className="row" style={{ gap: 8, color: shown?.valid === false ? "var(--bad)" : "var(--accent-dark)" }}>
              <Icon name={shown?.valid === false ? "cross" : "checkCircle"} />
              {!shown ? "Checking…" : shown.valid ? "Plan is valid" : "Plan is not valid"}
            </h2>
            <ul style={{ paddingLeft: 18, fontSize: 14, lineHeight: 1.6 }}>
              {shown?.valid && <>
                <li>{shown.plan?.steps.length} steps · all types allowed</li>
                <li>All drives are trusted devices</li>
                <li>All source folders and containers exist</li>
              </>}
              {shown?.errors.map((e, i) => <li key={i} className="error">{e.line ? `Line ${e.line}: ` : ""}{e.message}</li>)}
              {shown?.warnings.map((e, i) => <li key={`w${i}`} style={{ color: "var(--warn-text)" }}>{e.line ? `Line ${e.line}: ` : ""}{e.message}</li>)}
            </ul>
            {!isNew && (
              <p className="small muted">
                {doc?.saved ? `Last saved ${day(doc.saved.at)} by ${doc.saved.user} · ` : ""}
                <button type="button" className="link" onClick={() => void save.run(async () => setVersions(await api("GET", `/plans/${id}/versions`)))}>Versions</button>
                {" · "}<FileActions route="plans" what="plan" id={id} hash={doc?.hash} disabled={!doc || dirty} onDone={(next) => void onMoved(next)} />
              </p>
            )}
            {versions && (versions.length === 0 ? <p className="small muted">No earlier versions yet.</p> : (
              <ul className="small" style={{ paddingLeft: 18 }}>
                {versions.map((v) => (
                  <li key={v.id}>Replaced {dateTime(v.replacedAt)}
                    <button type="button" className="link" onClick={() => void save.run(async () => {
                      setText((await api<{ yaml: string }>("GET", `/plans/${id}/versions/${v.id}`)).yaml);
                    })}>Load into editor</button>
                  </li>
                ))}
              </ul>
            ))}
          </section>

          <section className="card" style={{ gap: 12 }}>
            <h2 className="label">Runs in this order</h2>
            <ol className="numbered">
              {shown?.plan?.steps.map((s, i) => (
                <li key={i}><span className="n">{i + 1}</span><span className="body">{s.name}</span><span className="type">{s.type}</span></li>
              ))}
            </ol>
          </section>

          <section className="card" style={{ gap: 12 }}>
            <h2 className="label">Built-in step types</h2>
            <dl className="stack" style={{ gap: 10 }}>
              {stepTypeHelp(sourceFolders).map(([t, d]) => <div key={t}><dt className="mono">{t}</dt><dd className="small" style={{ marginTop: 2 }}>{d}</dd></div>)}
            </dl>
            <h2 className="label">Custom step types</h2>
            <ErrorText text={custom.error} />
            {custom.data && custom.data.types.length === 0 && custom.data.errors.length === 0 && (
              <p className="small muted">None installed. Add a folder with a <code>step.yaml</code> and its scripts to <code>{custom.data.dir}</code>.</p>
            )}
            <dl className="stack" style={{ gap: 10 }}>
              {custom.data?.types.map((t) => (
                <div key={t.id}><dt className="mono">custom:{t.id}</dt>
                  <dd className="small" style={{ marginTop: 2 }}>{t.title} ({t.kind}){t.description ? `. ${t.description}` : ""}
                    {t.network && !custom.data!.network ? " Needs the network, which the runner does not have." : ""}</dd></div>
              ))}
            </dl>
            {custom.data?.errors.map((e) => <p key={e.id} className="small error"><code>{e.id}</code>: {e.message}</p>)}
            <h2 className="label">Optional automation</h2>
            <dl className="stack" style={{ gap: 10 }}>
              <div><dt className="mono">retention: {"{ keep_last: 6, keep_monthly: 12 }"}</dt>
                <dd className="small">On a dump step: delete older dumps after a successful run. Also keep_yearly.</dd></div>
              <div><dt className="mono">remind_after_days: 30</dt><dd className="small">Remind on the Backup screen when the plan has not completed for that long.</dd></div>
              <div><dt className="mono">plug_and_go: {"{ drives: [name], eject: on_success }"}</dt>
                <dd className="small">Start when that drive is plugged in. eject: on_success, always or never.</dd></div>
            </dl>
            <Note>Plans cannot contain commands. Unknown keys and paths outside <code>{sourceFolders}</code> are rejected on save. Built-in steps only delete
              through retention; custom steps run scripts installed on the server, which can do anything there.</Note>
          </section>
        </div>
      </div>
    </main>
  );
}

export function DryRun({ estimate: e }: { estimate: Estimate }) {
  return (
    <section className="card">
      <h2>Dry run — nothing was written</h2>
      {!e.validation.valid && <Note kind="bad">The saved plan is no longer valid: {e.validation.errors[0]?.message}</Note>}
      {e.driveError && <Note kind="warn">{e.driveError}</Note>}
      {e.driveName && (
        <>
          <Note kind={e.fits ? "ok" : "bad"}>
            Drive <code>{e.driveName}</code>: about {bytes(e.neededBytes)} to copy, {bytes(e.freeBytes)} free, {bytes(e.minFreeAfter)} to keep free —{" "}
            <strong>{e.fits ? "it fits" : "not enough space"}</strong>.
          </Note>
          <Changes estimate={e} />
        </>
      )}
    </section>
  );
}
