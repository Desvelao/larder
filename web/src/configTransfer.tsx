import { useState } from "react";
import { api, useAction } from "./api";
import { dateTime } from "./format";
import type { ImportReport } from "./types";
import { ConfirmPassword, ErrorText, Note, PasswordField } from "./ui";

function toBase64(bytes: Uint8Array) {
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
}

function download(name: string, base64: string) {
  const url = URL.createObjectURL(new Blob([Uint8Array.from(atob(base64), (c) => c.charCodeAt(0))]));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

export function ExportConfig() {
  const [passphrase, setPassphrase] = useState("");
  const [again, setAgain] = useState("");
  const [asking, setAsking] = useState(false);
  const [done, setDone] = useState("");
  const differ = !!again && passphrase !== again;
  return (
    <section className="card">
      <h2>Export the configuration</h2>
      <p>One file to rebuild this server: plans, templates, the dump schedule, trusted drives and stored drive keys, allowed networks and users.
        It is encrypted with the passphrase you choose. Backup history is not included.</p>
      <form className="inline" onSubmit={(e) => { e.preventDefault(); setDone(""); setAsking(true); }}>
        <PasswordField label="Passphrase (12+ characters)" value={passphrase} onChange={setPassphrase} auto="new-password" minLength={12} />
        <PasswordField label="Passphrase again" value={again} onChange={setAgain} auto="new-password" minLength={12} />
        <button type="submit" className="primary" disabled={passphrase !== again}>Export</button>
      </form>
      {differ && <p className="error">The passphrases differ.</p>}
      {asking && <ConfirmPassword title="Export the configuration?" confirm="Export" onClose={() => setAsking(false)}
        description="The file holds password hashes and drive keys. Keep it, and its passphrase, somewhere safe and away from the server."
        onConfirm={async (password) => {
          const out = await api<{ name: string; file: string }>("POST", "/config/export", { password, passphrase });
          download(out.name, out.file);
          setDone(out.name); setPassphrase(""); setAgain("");
        }} />}
      {done && <Note kind="ok">Downloaded {done}. Without the passphrase it cannot be opened.</Note>}
    </section>
  );
}

const actions = { add: "Add", replace: "Replace", same: "Unchanged", skip: "Skip" };

export function ImportConfig({ onDone }: { onDone: () => Promise<void> }) {
  const [file, setFile] = useState("");
  const [passphrase, setPassphrase] = useState("");
  const [report, setReport] = useState<ImportReport>();
  const [applied, setApplied] = useState(false);
  const [asking, setAsking] = useState(false);
  const action = useAction();
  const reset = () => { setReport(undefined); setApplied(false); };
  return (
    <section className="card">
      <h2>Import a configuration</h2>
      <p>You see what would change first. Files with the same name are replaced (the old version is kept); drives and users are only added.
        Nothing is removed.</p>
      <form className="inline" onSubmit={(e) => {
        e.preventDefault();
        reset();
        void action.run(async () => setReport(await api<ImportReport>("POST", "/config/preview", { file, passphrase })));
      }}>
        <label className="field">Export file
          <input type="file" accept={`.${__APP_SLUG__}cfg`} required onChange={(e) => {
            reset();
            const f = e.target.files?.[0];
            setFile("");
            if (f) void f.arrayBuffer().then((b) => setFile(toBase64(new Uint8Array(b))));
          }} />
        </label>
        <PasswordField label="Its passphrase" value={passphrase} onChange={(v) => { reset(); setPassphrase(v); }} auto="off" />
        <button type="submit" className="outline" disabled={!file || action.busy}>{action.busy ? "Reading…" : "Preview"}</button>
      </form>
      <ErrorText text={action.error} />
      {report && (
        <>
          <p className="small muted">{applied ? "Imported" : "Preview of"} the export made {dateTime(report.created)}.</p>
          <div className="table"><table>
            <thead><tr><th>What</th><th>Name</th><th>{applied ? "Done" : "Would"}</th><th>Note</th></tr></thead>
            <tbody>{report.items.map((i) => (
              <tr key={`${i.kind}-${i.name}`}>
                <td>{i.kind}</td><td className="mono break">{i.name}</td>
                <td><span className={`pill ${i.action === "skip" ? "warn" : i.action === "same" ? "grey" : ""}`}>{actions[i.action]}</span></td>
                <td className="small">{i.note}</td>
              </tr>
            ))}</tbody>
          </table></div>
          {applied
            ? <Note kind="ok">Import finished. Check each plan: a plan stays invalid until its drives, folders and containers exist.</Note>
            : <div><button type="button" className="primary" onClick={() => setAsking(true)}>Import</button></div>}
        </>
      )}
      {asking && <ConfirmPassword title="Import this configuration?" confirm="Import" onClose={() => setAsking(false)}
        description="Users in the file will be able to sign in with their old passwords."
        onConfirm={async (password) => {
          setReport(await api<ImportReport>("POST", "/config/import", { file, passphrase, password }));
          setApplied(true);
          await onDone();
        }} />}
    </section>
  );
}
