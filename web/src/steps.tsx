import { useEffect, useState, type ReactNode } from "react";
import {
  addCustomStep, addStep, customPrefix, isCustom, isDump, maintenanceApps, moveStep, readPlan, removeStep, setParam, setStep, setValue,
  stepTypes, type Path, type StepType, type Value,
} from "./planDoc";
import type { CustomStepType, Step, TrustedDrive } from "./types";
import { Note } from "./ui";

/** A text or number input. An optional one removes its key when emptied. */
function Input({ label, value, onChange, type = "text", optional, hint, list }: {
  label: string; value: unknown; onChange: (v: string | number | undefined) => void;
  type?: "text" | "number"; optional?: boolean; hint?: string; list?: string;
}) {
  return (
    <label className="field">{label}
      <input type={type} value={value === undefined || value === null ? "" : String(value)} placeholder={hint} list={list}
        min={type === "number" ? 1 : undefined}
        onChange={(e) => {
          const v = e.target.value;
          if (v === "" && (optional || type === "number")) onChange(undefined);
          else onChange(type === "number" ? Number(v) : v);
        }} />
    </label>
  );
}

/** One entry per line, written to the plan when the box loses focus. */
function Lines({ label, value, onChange }: { label: string; value: string[]; onChange: (v: string[] | undefined) => void }) {
  const joined = value.join("\n");
  const [text, setText] = useState(joined);
  useEffect(() => setText(joined), [joined]);
  return (
    <label className="field">{label}
      <textarea rows={Math.max(2, text.split("\n").length)} spellCheck={false} className="mono" value={text}
        onChange={(e) => setText(e.target.value)}
        onBlur={() => {
          const next = text.split("\n").filter((l) => l.trim() !== "");
          if (next.join("\n") !== joined) onChange(next.length ? next : undefined);
        }} />
    </label>
  );
}

function Check({ label, checked, onChange }: { label: ReactNode; checked: boolean; onChange: (v: boolean) => void }) {
  return <label className="check"><input type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} />{label}</label>;
}

function Drives({ legend, names, selected, onChange }: { legend: string; names: string[]; selected: string[]; onChange: (v: string[]) => void }) {
  // Names in the plan that are not trusted stay visible, so they can be removed.
  const all = [...new Set([...names, ...selected])];
  return (
    <fieldset className="plain">
      <legend>{legend}</legend>
      {all.length === 0 && <p className="small muted">No trusted drive yet.</p>}
      <div className="row">
        {all.map((n) => (
          <Check key={n} checked={selected.includes(n)} label={<code>{n}{names.includes(n) ? "" : " (not trusted)"}</code>}
            onChange={(on) => onChange(on ? [...selected, n] : selected.filter((x) => x !== n))} />
        ))}
      </div>
    </fieldset>
  );
}

/** The inputs of a custom step, made from its type's parameters. */
function Params({ step: s, type, pathHint, set }: {
  step: Partial<Step>; type: CustomStepType; pathHint: string; set: (name: string, v: Value) => void;
}) {
  return (
    <>
      {(type.params ?? []).map((p) => {
        const value = s.params?.[p.id];
        const label = p.required ? p.label : `${p.label} (optional)`;
        if (p.options) {
          return (
            <label key={p.id} className="field">{label}
              <select value={String(value ?? "")} onChange={(e) => set(p.id, e.target.value || undefined)}>
                <option value="">{p.default ? `Default: ${p.default}` : "Choose…"}</option>
                {[...new Set([...p.options, ...(value ? [String(value)] : [])])].map((o) => <option key={o}>{o}</option>)}
              </select>
            </label>
          );
        }
        return <Input key={p.id} label={label} optional type={p.type === "number" ? "number" : "text"} value={value}
          hint={p.default ?? (p.type === "folder" || p.type === "file" ? pathHint : undefined)} onChange={(v) => set(p.id, v)} />;
      })}
    </>
  );
}

function StepFields({ step: s, custom, pathHint, set, param }: {
  step: Partial<Step>; custom?: CustomStepType; pathHint: string; set: (key: keyof Step, v: Value) => void; param: (name: string, v: Value) => void;
}) {
  const type = s.type ?? "";
  const text = (key: keyof Step, label: string, hint?: string) => <Input label={label} hint={hint} value={s[key]} onChange={(v) => set(key, v)} />;
  const retention = s.retention ?? {};
  const keep = (key: "keep_last" | "keep_monthly" | "keep_yearly", label: string) => (
    <Input label={label} type="number" optional value={retention[key]} hint="off" onChange={(v) => {
      const next = { ...retention, [key]: v as number | undefined };
      const clean = Object.fromEntries(Object.entries(next).filter(([, x]) => x !== undefined)) as Record<string, number>;
      set("retention", Object.keys(clean).length ? clean : undefined);
    }} />
  );
  const writesDest = custom ? custom.kind !== "action" : s.dest !== undefined;
  const dated = isDump(type) || custom?.kind === "file";
  return (
    <>
      {isCustom(type) && <p className="small muted">{custom
        ? <>{custom.description}{custom.hasUndo ? " Its undo script runs when the run ends." : ""}</>
        : "This step type is not installed, or cannot be used. Edit its settings in the YAML view."}</p>}
      <div className="fields">
        {(type === "copy" || type === "sqlite_snapshot") && text("source", type === "copy" ? "Folder on the server" : "SQLite file on the server", pathHint)}
        {(type.startsWith("container_") || type.startsWith("maintenance_")) && text("container", "Container")}
        {(type === "postgres_dump" || type === "mysql_dump") && <>
          <Input label="Container" optional hint={s.server ? "" : "a database in Docker"} value={s.container} onChange={(v) => set("container", v)} />
          <Input label="Or server on the host" optional hint={s.container ? "" : "name from databases.yaml"} value={s.server} onChange={(v) => set("server", v)} />
        </>}
        {(type === "postgres_dump" || type === "mysql_dump") && text("database", "Database")}
        {type.startsWith("maintenance_") && (
          <label className="field">Application
            <select value={s.app ?? ""} onChange={(e) => set("app", e.target.value)}>
              {[...new Set([...maintenanceApps, ...(s.app ? [s.app] : [])])].map((a) => <option key={a}>{a}</option>)}
            </select>
          </label>
        )}
        {(type === "copy" || isDump(type) || (isCustom(type) && writesDest)) && text("dest", "Folder on the drive", "Folder/")}
        {custom && <Params step={s} type={custom} pathHint={pathHint} set={param} />}
        {type === "verify" && <Input label="Files to check" type="number" value={s.sample_files} onChange={(v) => set("sample_files", v)} />}
      </div>
      {type === "copy" && <>
        <Lines label="Exclude patterns, one per line" value={Array.isArray(s.exclude) ? s.exclude.map(String) : []} onChange={(v) => set("exclude", v)} />
        <Check checked={s.snapshot === true} onChange={(v) => set("snapshot", v || undefined)}
          label="Snapshots: a dated folder per run, with unchanged files hard linked (not on exFAT or FAT)" />
      </>}
      {dated && (
        <fieldset className="plain">
          <legend>Retention — deletes older dumps in this folder after a successful run. Empty keeps everything.</legend>
          <div className="fields">{keep("keep_last", "Newest")}{keep("keep_monthly", "Monthly")}{keep("keep_yearly", "Yearly")}</div>
          {s.keep_last !== undefined && (
            <p className="small muted">The old <code>keep_last: {s.keep_last}</code> key deletes nothing.{" "}
              <button type="button" className="link" onClick={() => set("keep_last", undefined)}>Remove it</button>
            </p>
          )}
        </fieldset>
      )}
    </>
  );
}

/** The plan as a form. Every change is written straight into the YAML text. */
export function StepEditor({ text, onChange, drives, custom = [], dataDir, sourceDirs = [] }: {
  text: string; onChange: (text: string) => void; drives: TrustedDrive[]; custom?: CustomStepType[]; dataDir?: string; sourceDirs?: string[];
}) {
  const pathHint = dataDir ? [dataDir, ...sourceDirs].map((d) => `${d}/…`).join(" or ") : "";
  const [adding, setAdding] = useState("copy");
  const find = (type?: string) => custom.find((c) => customPrefix + c.id === type);
  const parsed = readPlan(text);
  if (!parsed.view) {
    return (
      <section className="card grow">
        <Note kind="bad" icon="warn">
          The YAML has a syntax error{parsed.error.line ? ` on line ${parsed.error.line}` : ""}: {parsed.error.message} Fix it in the YAML view.
        </Note>
      </section>
    );
  }
  const p = parsed.view;
  const names = drives.map((d) => d.name);
  const set = (path: Path, v: Value) => onChange(setValue(text, path, v));
  const auto = p.plug_and_go;
  return (
    <section className="grow stack" aria-label="Plan steps" style={{ gap: 16 }}>
      <div className="card">
        <h2 className="label">Plan</h2>
        <div className="fields">
          <Input label="Name" value={p.name} onChange={(v) => set(["name"], v)} />
          <Input label="Top folder on the drive" optional hint="/" value={p.target.root} onChange={(v) => set(["target", "root"], v)} />
          <Input label="Space to keep free" optional hint="20GB" value={p.checks.min_free_after} onChange={(v) => set(["checks", "min_free_after"], v)} />
          <Input label="Remind after (days)" type="number" optional hint="off" value={p.remind_after_days} onChange={(v) => set(["remind_after_days"], v)} />
        </div>
        <Drives legend="Drives this plan may write to" names={names} selected={p.target.trusted_drives}
          onChange={(v) => set(["target", "trusted_drives"], v)} />
        <Check checked={p.checks.stop_on_error !== false} label="Stop at the first failed step"
          onChange={(v) => set(["checks", "stop_on_error"], v)} />
        <Check checked={!!auto} label="Plug-and-go: start when a drive is connected"
          onChange={(v) => onChange(v
            ? setValue(setValue(text, ["plug_and_go", "drives"], p.target.trusted_drives.slice(0, 1)), ["plug_and_go", "eject"], "on_success")
            : setValue(text, ["plug_and_go"], undefined))} />
        {auto && <>
          <Drives legend="Plug-and-go drives" names={p.target.trusted_drives} selected={auto.drives} onChange={(v) => set(["plug_and_go", "drives"], v)} />
          <label className="field">Eject the drive
            <select value={auto.eject ?? "on_success"} onChange={(e) => set(["plug_and_go", "eject"], e.target.value)}>
              <option value="on_success">if the backup succeeds</option>
              <option value="always">always</option>
              <option value="never">never</option>
            </select>
          </label>
        </>}
      </div>

      <ol className="plain-list">
        {p.steps.map((s, i) => (
          <li key={i} className="card" aria-label={`Step ${i + 1}`}>
            <div className="between">
              <h2>{i + 1}. <span className="type">{s.type}</span></h2>
              <span className="row" style={{ gap: 4 }}>
                <button type="button" disabled={i === 0} onClick={() => onChange(moveStep(text, i, -1))}>Up</button>
                <button type="button" disabled={i === p.steps.length - 1} onClick={() => onChange(moveStep(text, i, 1))}>Down</button>
                <button type="button" className="danger" onClick={() => onChange(removeStep(text, i))}>Remove</button>
              </span>
            </div>
            <Input label="Step name" value={s.name} onChange={(v) => onChange(setStep(text, i, "name", v))} />
            <StepFields step={s} custom={find(s.type)} pathHint={pathHint} set={(key, v) => onChange(setStep(text, i, key, v))}
              param={(name, v) => onChange(setParam(text, i, name, v))} />
          </li>
        ))}
      </ol>

      <div className="card">
        <div className="row" style={{ alignItems: "flex-end" }}>
          <label className="field">Add a step
            <select value={adding} onChange={(e) => setAdding(e.target.value)}>
              {stepTypes.filter((t) => t !== "container_start" && t !== "maintenance_off").map((t) => <option key={t}>{t}</option>)}
              {custom.length > 0 && (
                <optgroup label="Custom">
                  {custom.map((c) => <option key={c.id} value={customPrefix + c.id}>{c.title}</option>)}
                </optgroup>
              )}
            </select>
          </label>
          <button type="button" className="outline" onClick={() => {
            const type = find(adding);
            onChange(type ? addCustomStep(text, type) : addStep(text, adding as StepType));
          }}>Add</button>
        </div>
        {(adding === "container_stop" || adding === "maintenance_on") && (
          <p className="small muted">The step that undoes it is added too. Move the steps to be backed up between the two.</p>
        )}
      </div>
    </section>
  );
}
