import { useEffect, useState } from "react";
import { api, ApiError, message, useAction, useLoad } from "../api";
import { dateTime, day } from "../format";
import type { TemplateCheck, TemplateDocument, TemplateList } from "../types";
import { FileActions } from "../fileActions";
import { ConfirmPassword, ErrorText, Icon, Loading, Note } from "../ui";
import { confirmDiscard, useUnsaved } from "../unsaved";
import { useCheck } from "../validation";
import { YamlEditor } from "../yamlEditor";

const NEW = "+new";

/** The shape of a template file, with nothing about any installation. */
const skeleton = `# A template is a plan with \${field_id} where values differ.
template: 1
name: New template
fields:
  - id: drive
    label: Backup drive
    type: drive
plan:
  version: 1
  name: New plan
  target:
    trusted_drives:
      - \${drive}
  steps: []
`;

let draft = "";
/** Opens the template editor on a new, unsaved template. */
export function newTemplate(yaml: string) {
  draft = yaml;
  window.location.hash = `#/templates/${NEW}`;
}

export function Templates({ initial }: { initial?: string }) {
  const list = useLoad<TemplateList>("/templates");
  const [selected, setSelected] = useState(initial ?? "");
  useEffect(() => { if (initial) setSelected(initial); }, [initial]);
  const id = selected || list.data?.templates[0]?.id || (list.data ? NEW : "");
  if (!id) return <main><ErrorText text={list.error} /><Loading error={list.error} retry={list.reload} /></main>;
  const pick = (next: string) => {
    if (!confirmDiscard()) return;
    draft = "";
    setSelected(next);
  };
  return <Editor key={id} id={id} list={list.data} onPick={pick}
    onCreated={(next) => { draft = ""; setSelected(next); void list.reload(); }} onSaved={list.reload}
    onMoved={async (next) => { await list.reload(); setSelected(next); }} />;
}

function Editor({ id, list, onPick, onCreated, onSaved, onMoved }: {
  id: string; list?: TemplateList; onPick: (id: string) => void;
  onCreated: (id: string) => void; onSaved: () => void; onMoved: (id: string) => Promise<void>;
}) {
  const isNew = id === NEW;
  const [start] = useState(() => draft || skeleton);
  const [doc, setDoc] = useState<TemplateDocument>();
  const [text, setText] = useState(isNew ? start : "");
  const [fileName, setFileName] = useState("");
  const [loadError, setLoadError] = useState("");
  const { checked, setChecked, error: checkError } =
    useCheck(text, isNew || !!doc, (yaml) => api<TemplateCheck>("POST", "/templates/validate", { yaml }));
  const [asking, setAsking] = useState(false);
  const [saved, setSaved] = useState(false);
  const [versions, setVersions] = useState<{ id: string; replacedAt: string }[]>();
  const action = useAction();

  const load = () => api<TemplateDocument>("GET", `/templates/${id}`).then((d) => {
    setDoc(d);
    setText(d.yaml);
    setChecked({ text: d.yaml, result: d.check });
    setLoadError("");
  }).catch((e) => setLoadError(message(e)));
  useEffect(() => { if (!isNew) void load(); }, [id, isNew]); // eslint-disable-line react-hooks/exhaustive-deps

  const dirty = isNew || (!!doc && text !== doc.yaml);
  // An untouched new template is nothing to lose.
  useUnsaved(doc ? text !== doc.yaml : isNew && text !== skeleton);

  const current = checked?.text === text ? checked.result : undefined;
  const shown = current ?? checked?.result;
  const target = isNew ? fileName : id;

  const save = async (password: string) => {
    try {
      const d = await api<TemplateDocument>("PUT", `/templates/${target}`, { yaml: text, hash: doc?.hash ?? "", password });
      if (isNew) return onCreated(d.id);
      setDoc(d);
      setVersions(undefined);
      setSaved(true);
      onSaved();
    } catch (e) {
      if (e instanceof ApiError && e.issues?.length) setChecked({ text, result: { valid: false, errors: e.issues, warnings: [] } });
      throw e;
    }
  };

  return (
    <main style={{ gap: 20 }}>
      <div className="between" style={{ alignItems: "flex-end" }}>
        <div className="row" style={{ alignItems: "flex-end" }}>
          <label className="field"><span className="small muted">Plan template</span>
            <select value={id} onChange={(e) => onPick(e.target.value)} style={{ fontSize: 20, fontWeight: 700 }}>
              {list?.templates.map((t) => <option key={t.id} value={t.id}>{t.check.template?.name || t.id}</option>)}
              <option value={NEW}>+ New template</option>
            </select>
          </label>
          {isNew ? (
            <label className="field"><span className="small muted">File name</span>
              <input className="mono" placeholder="my-app" value={fileName} onChange={(e) => setFileName(e.target.value)} />
            </label>
          ) : <span className="mono muted small break">{doc?.path}</span>}
        </div>
        <div className="row">
          <button type="button" disabled={isNew || !dirty} onClick={() => setText(doc!.yaml)}>Revert</button>
          <button type="button" className="primary" disabled={!dirty || !current?.valid || !target}
            onClick={() => { setSaved(false); setAsking(true); }}>Save template</button>
        </div>
      </div>
      <ErrorText text={loadError || action.error || checkError} />
      {loadError && !doc && <div className="row"><button type="button" onClick={() => void load()}>Try again</button></div>}
      {saved && !dirty && <Note kind="ok">Template saved. Plans already made from it do not change.</Note>}
      {asking && (
        <ConfirmPassword title={`Save ${target}.yaml`} description="A template decides what new plans do." confirm="Save template"
          onConfirm={save} onClose={() => setAsking(false)} />
      )}
      <div className="columns">
        <YamlEditor label="Template YAML" title={`${target || "new-template"}.yaml${dirty && !isNew ? " · unsaved" : ""}`}
          valid={current?.valid} status={current ? (current.valid ? "✓ Valid" : "✕ Not valid") : "Checking…"}
          badLines={new Set(current?.errors.map((e) => e.line))} text={text} onChange={setText} />
        <div className="side stack" style={{ gap: 20 }}>
          <section className="card" style={{ gap: 10 }}>
            <h2 className="row" style={{ gap: 8, color: shown?.valid === false ? "var(--bad)" : "var(--accent-dark)" }}>
              <Icon name={shown?.valid === false ? "cross" : "checkCircle"} />
              {!shown ? "Checking…" : shown.valid ? "Template is valid" : "Template is not valid"}
            </h2>
            <ul style={{ paddingLeft: 18, fontSize: 14, lineHeight: 1.6 }}>
              {shown?.errors.map((e, i) => <li key={i} className="error">{e.line ? `Line ${e.line}: ` : ""}{e.message}</li>)}
              {shown?.warnings.map((e, i) => <li key={`w${i}`} style={{ color: "var(--warn-text)" }}>{e.line ? `Line ${e.line}: ` : ""}{e.message}</li>)}
            </ul>
            {shown?.valid && <p className="small muted">The plan itself is checked when you make one from this template.</p>}
            {!isNew && (
              <p className="small muted">
                {doc?.saved ? `Last saved ${day(doc.saved.at)} by ${doc.saved.user} · ` : ""}
                <button type="button" className="link" onClick={() => void action.run(async () => setVersions(await api("GET", `/templates/${id}/versions`)))}>Versions</button>
                {" · "}<FileActions route="templates" what="template" id={id} hash={doc?.hash} disabled={!doc || dirty} onDone={(next) => void onMoved(next)} />
              </p>
            )}
            {versions && (versions.length === 0 ? <p className="small muted">No earlier versions yet.</p> : (
              <ul className="small" style={{ paddingLeft: 18 }}>
                {versions.map((v) => (
                  <li key={v.id}>Replaced {dateTime(v.replacedAt)}
                    <button type="button" className="link" onClick={() => void action.run(async () => {
                      setText((await api<{ yaml: string }>("GET", `/templates/${id}/versions/${v.id}`)).yaml);
                    })}>Load into editor</button>
                  </li>
                ))}
              </ul>
            ))}
          </section>
          <section className="card" style={{ gap: 12 }}>
            <h2 className="label">Fields</h2>
            <dl className="stack" style={{ gap: 10 }}>
              <div><dt className="mono">id, label, type</dt><dd className="small">type: text, number, drive, container, database or folder. Use the value as <code>{"${id}"}</code>.</dd></div>
              <div><dt className="mono">default</dt><dd className="small">Filled into the form.</dd></div>
              <div><dt className="mono">pattern, message</dt><dd className="small">A regular expression the whole value must match, and the text shown if it does not.</dd></div>
              <div><dt className="mono">options</dt><dd className="small">The only values allowed.</dd></div>
              <div><dt className="mono">min, max</dt><dd className="small">Limits of a number.</dd></div>
              <div><dt className="mono">min_length, max_length</dt><dd className="small">Limits of a text or database name.</dd></div>
            </dl>
          </section>
        </div>
      </div>
    </main>
  );
}
