import { useEffect, useState } from "react";
import { api, message, useLoad } from "../api";
import type { Field, Rendered, Status, TemplateList } from "../types";
import { ErrorText, Note } from "../ui";

/** A plan with nothing filled in: no application, folder or drive is assumed. */
export const emptyPlan = `# Backup plan — steps run top to bottom, one at a time
version: 1
name: New plan

target:
  trusted_drives: []

steps: []
`;

type Start = (yaml: string, fileName: string) => void;

/** Chooses how a new plan starts: from one of the user's templates, or empty. */
export function NewPlan({ onStart }: { onStart: Start }) {
  const list = useLoad<TemplateList>("/templates");
  const [chosen, setChosen] = useState("");
  const template = list.data?.templates.find((t) => t.id === chosen)?.check.template;
  return (
    <section className="card">
      <h2>New plan</h2>
      <ErrorText text={list.error} />
      {list.data?.templates.length === 0 && (
        <Note>You have no plan templates yet. Add YAML files to <code>{list.data.folder}</code>, or <a href="#/templates">create one here</a>.</Note>
      )}
      <ul className="list">
        {list.data?.templates.map((t) => (
          <li key={t.id}>
            <div className="grow">
              <strong>{t.check.template?.name || t.id}</strong>
              <p className="small muted">{t.check.valid ? t.check.template?.description : `Not usable: ${t.check.errors[0]?.message}`}</p>
            </div>
            {t.check.valid
              ? <button type="button" aria-pressed={chosen === t.id} onClick={() => setChosen(t.id)}>Use template</button>
              : <a href={`#/templates/${t.id}`}>Fix the template</a>}
          </li>
        ))}
      </ul>
      {template && <TemplateForm key={chosen} id={chosen} fields={template.fields} onStart={onStart} />}
      <div className="row"><button type="button" onClick={() => onStart(emptyPlan, "")}>Start with an empty plan</button></div>
    </section>
  );
}

// A folder or file default without a leading "/" is relative to the data folder.
const relativeDefault = (f: Field) => (f.type === "folder" || f.type === "file") && !!f.default && !f.default.startsWith("/");
const fieldDefault = (f: Field, dataDir?: string) =>
  relativeDefault(f) ? (dataDir ? `${dataDir.replace(/\/+$/, "")}/${f.default}` : "") : f.default ?? "";

function TemplateForm({ id, fields, onStart }: { id: string; fields: Field[]; onStart: Start }) {
  const status = useLoad<Status>("/status");
  const drives = status.data?.trusted.map((d) => d.name) ?? [];
  const dataDir = status.data?.dataDir;
  const [values, setValues] = useState<Record<string, string>>(() => Object.fromEntries(fields.map((f) => [f.id, fieldDefault(f, dataDir)])));
  const [touched, setTouched] = useState<Record<string, boolean>>({});
  // Defaults inside the data folder are filled in once its path is known.
  useEffect(() => {
    if (!dataDir) return;
    setValues((all) => ({ ...all, ...Object.fromEntries(fields.filter((f) => relativeDefault(f) && !all[f.id]).map((f) => [f.id, fieldDefault(f, dataDir)])) }));
  }, [dataDir, fields]);
  const [result, setResult] = useState<{ for: string; rendered: Rendered }>();
  const [error, setError] = useState("");
  const key = JSON.stringify(values);

  // The runner checks the values shortly after typing stops.
  useEffect(() => {
    let stale = false;
    const timer = window.setTimeout(() => {
      api<Rendered>("POST", `/templates/${id}/render`, { values })
        .then((rendered) => { if (!stale) { setResult({ for: key, rendered }); setError(""); } })
        .catch((e) => { if (!stale) setError(message(e)); });
    }, 400);
    return () => { stale = true; window.clearTimeout(timer); };
  }, [id, key]); // eslint-disable-line react-hooks/exhaustive-deps

  const current = result?.for === key ? result.rendered : undefined;
  const errors = (current ?? result?.rendered)?.errors ?? [];
  const set = (field: string, v: string) => {
    setValues((all) => ({ ...all, [field]: v }));
    setTouched((all) => ({ ...all, [field]: true }));
  };
  return (
    <form className="template-form" onSubmit={(e) => { e.preventDefault(); if (current?.yaml) onStart(current.yaml, id); }}>
      <div className="fields">
        {fields.map((f) => {
          const choices = f.options ?? (f.type === "drive" ? drives : undefined);
          // Empty fields are not marked until the user has been there.
          const problem = touched[f.id] || values[f.id] ? errors.find((e) => e.field === f.id)?.message : undefined;
          const props = {
            id: `field-${f.id}`, value: values[f.id], "aria-invalid": !!problem, "aria-describedby": problem ? `error-${f.id}` : undefined,
          };
          return (
            <div key={f.id} className="field">
              <label htmlFor={props.id}>{f.label}</label>
              {choices ? (
                <select {...props} onChange={(e) => set(f.id, e.target.value)}>
                  <option value="">Choose…</option>
                  {choices.map((c) => <option key={c}>{c}</option>)}
                </select>
              ) : (
                <input {...props} type={f.type === "number" ? "number" : "text"} min={f.min} max={f.max}
                  onChange={(e) => set(f.id, e.target.value)} />
              )}
              {problem && <span id={`error-${f.id}`} className="error">{problem}</span>}
            </div>
          );
        })}
      </div>
      <ErrorText text={error || errors.filter((e) => !e.field).map((e) => e.message).join(" · ")} />
      {current?.validation && !current.validation.valid && (
        <Note kind="warn">The plan from these values still has problems, which you can fix in the editor: {current.validation.errors[0]?.message}</Note>
      )}
      <div className="row"><button type="submit" className="primary" disabled={!current?.yaml}>Create plan</button></div>
    </form>
  );
}
