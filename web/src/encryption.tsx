import { useEffect, useState } from "react";
import { api, useAction } from "./api";
import { bytes } from "./format";
import type { Candidate, Drive, Formatted } from "./types";
import { ConfirmPassword, ErrorText, Icon, Note } from "./ui";

const namePattern = { pattern: "[a-z0-9][a-z0-9\\-]{0,39}", title: "Lower-case letters, digits and dashes" };

/** Opens a locked drive whose key is not stored on the server. */
export function Unlock({ drive, reload }: { drive: Drive; reload: () => Promise<void> }) {
  const [key, setKey] = useState("");
  const action = useAction();
  return (
    <form className="inline" onSubmit={(e) => {
      e.preventDefault();
      void action.run(async () => { await api("POST", "/drives/unlock", { uuid: drive.uuid, key }); setKey(""); await reload(); });
    }}>
      <label className="field">Recovery key of <code>{drive.trustedName}</code>
        <input className="mono" required autoComplete="off" spellCheck={false} value={key} onChange={(e) => setKey(e.target.value)} />
      </label>
      <button type="submit" className="primary" disabled={action.busy}><Icon name="lock" />{action.busy ? "Unlocking…" : "Unlock"}</button>
      <ErrorText text={action.error} />
    </form>
  );
}

function KeyMode({ mode, onChange }: { mode: string; onChange: (m: string) => void }) {
  return (
    <fieldset className="plain">
      <legend>How is the drive unlocked?</legend>
      <label className="check"><input type="radio" name="mode" checked={mode === "stored"} onChange={() => onChange("stored")} />
        <span><strong>By itself.</strong> The key is kept on the server, so one-click and plug-and-go backups work. It protects a lost drive, not one taken together with the server.</span></label>
      <label className="check"><input type="radio" name="mode" checked={mode === "typed"} onChange={() => onChange("typed")} />
        <span><strong>By typing the key.</strong> Nothing is kept. An administrator enters it each time the drive is plugged in.</span></label>
    </fieldset>
  );
}

// A new drive's key exists nowhere else until it is trusted, so it is kept
// here, in memory only, while the user moves between pages.
let pending: Formatted | undefined;
const warn = (e: BeforeUnloadEvent) => e.preventDefault();
function keep(f: Formatted | undefined) {
  pending = f;
  if (f) window.addEventListener("beforeunload", warn);
  else window.removeEventListener("beforeunload", warn);
}

/** The recovery sheet of a newly encrypted drive, and the step that trusts it. */
function RecoverySheet({ formatted, onDone }: { formatted: Formatted; onDone: () => Promise<void> }) {
  const [saved, setSaved] = useState(false);
  const [mode, setMode] = useState("stored");
  const [asking, setAsking] = useState(false);
  return (
    <section className="card attention">
      <div className="print-sheet stack" style={{ gap: 12 }}>
        <h2>Recovery key for drive “{formatted.name}”</h2>
        <p className="key mono">{formatted.key}</p>
        <p className="small">Drive ID <code>{formatted.uuid}</code> · made {new Date().toLocaleDateString("en-GB")}</p>
        <p className="small">This key is the only way to open the drive without the server. On a Linux computer, open the drive in the file manager
          and enter the key with its dashes. Without the key the files cannot be recovered by anyone.</p>
      </div>
      <Note kind="warn" icon="warn">Print this or save it in a password manager now. It is not shown again, and closing or reloading the page loses it.</Note>
      <div className="row"><button type="button" onClick={() => window.print()}>Print</button></div>
      <label className="check"><input type="checkbox" checked={saved} onChange={(e) => setSaved(e.target.checked)} />I have printed or saved this key somewhere safe</label>
      <KeyMode mode={mode} onChange={setMode} />
      <div className="row"><button type="button" className="primary" disabled={!saved} onClick={() => setAsking(true)}>Trust this drive</button></div>
      {asking && <ConfirmPassword title={`Trust ${formatted.name}?`} confirm="Trust this drive" onClose={() => setAsking(false)}
        description={<>Backups may write to the drive named <code>{formatted.name}</code>.</>}
        onConfirm={async (password) => {
          await api("POST", "/drives/trust-encrypted", { uuid: formatted.uuid, name: formatted.name, key: formatted.key, mode, password });
          keep(undefined);
          await onDone();
        }} />}
    </section>
  );
}

/** Erases a blank or empty drive and encrypts it. */
export function EncryptDrive({ onDone }: { onDone: () => Promise<void> }) {
  const [formatted, setFormatted] = useState(pending);
  const [list, setList] = useState<Candidate[]>();
  const [chosen, setChosen] = useState<Candidate>();
  const [name, setName] = useState("");
  const [confirm, setConfirm] = useState("");
  const [asking, setAsking] = useState(false);
  const look = useAction();
  const find = () => void look.run(async () => { setChosen(undefined); setList(await api<Candidate[]>("GET", "/drives/candidates")); });
  useEffect(() => { setConfirm(""); }, [chosen]);

  if (formatted) {
    return <RecoverySheet formatted={formatted} onDone={async () => { setFormatted(undefined); setList(undefined); await onDone(); }} />;
  }
  const matches = !!chosen && confirm.trim().toLowerCase() === chosen.confirm.toLowerCase();
  return (
    <section className="card">
      <div className="between">
        <h2>Make an encrypted drive</h2>
        <button type="button" className="outline" disabled={look.busy} onClick={find}>{list ? "Look again" : "Look for drives"}</button>
      </div>
      <p className="small muted">Optional, for example for a drive kept offsite. This <strong>erases</strong> the drive, so only a blank drive,
        or one with a single empty file system, is accepted. Drives holding files are refused and left untouched.</p>
      <ErrorText text={look.error} />
      {list?.length === 0 && <p className="muted">No USB drive is connected.</p>}
      <ul className="list">
        {list?.map((c) => (
          <li key={c.id}>
            <div className="grow">
              <strong>{c.label || "No label"}</strong> · {bytes(c.sizeBytes)}
              <div className="small muted">{c.model} · {c.filesystem || "blank"}</div>
              {c.refused && <div className="small error">Cannot be used: {c.refused}.</div>}
            </div>
            {!c.refused && <button type="button" aria-pressed={chosen?.id === c.id} onClick={() => setChosen(c)}>Choose</button>}
          </li>
        ))}
      </ul>
      {chosen && (
        <form className="template-form" onSubmit={(e) => { e.preventDefault(); if (matches) setAsking(true); }}>
          <label className="field">Name (used in plans)
            <input className="mono" required {...namePattern} value={name} onChange={(e) => setName(e.target.value)} />
          </label>
          <label className="field"><span>To confirm, type <code>{chosen.confirm}</code></span>
            <input className="mono" required autoComplete="off" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
          </label>
          <div className="row"><button type="submit" className="danger" disabled={!matches || !name}>Erase and encrypt…</button></div>
        </form>
      )}
      {chosen && asking && <ConfirmPassword danger title="Erase this drive?" confirm="Erase and encrypt" onClose={() => setAsking(false)}
        description={<>Everything on <strong>{chosen.label || chosen.model}</strong> ({bytes(chosen.sizeBytes)}) is erased. This takes a minute; keep it plugged in.</>}
        onConfirm={async (password) => {
          const out = await api<Formatted>("POST", "/drives/format", { id: chosen.id, name, confirm, password });
          keep(out);
          setFormatted(out);
        }} />}
    </section>
  );
}

/** An encrypted drive the server does not know: trusted by proving its key. */
export function NewEncryptedDrive({ drive, onIgnore, onDone }: { drive: Drive; onIgnore: () => void; onDone: () => Promise<void> }) {
  const [name, setName] = useState("");
  const [key, setKey] = useState("");
  const [mode, setMode] = useState("stored");
  const [asking, setAsking] = useState(false);
  return (
    <section className="card attention">
      <div className="title">
        <div className="badge warn"><Icon name="lock" size={26} /></div>
        <div className="text">
          <h2 style={{ fontSize: 20 }}>Encrypted drive detected</h2>
          <p>{bytes(drive.sizeBytes)} · <code className="break">UUID {drive.uuid}</code></p>
        </div>
      </div>
      <p className="small muted">If this panel encrypted the drive, enter its recovery key to trust it again. Nothing on it is changed.</p>
      <form className="stack" style={{ gap: 14 }} onSubmit={(e) => { e.preventDefault(); setAsking(true); }}>
        <div className="fields">
          <label className="field">Name (used in plans)<input className="mono" required {...namePattern} value={name} onChange={(e) => setName(e.target.value)} /></label>
          <label className="field">Recovery key<input className="mono" required autoComplete="off" spellCheck={false} value={key} onChange={(e) => setKey(e.target.value)} /></label>
        </div>
        <KeyMode mode={mode} onChange={setMode} />
        <div className="row"><button type="button" onClick={onIgnore}>Ignore</button><button type="submit" className="primary">Trust this drive</button></div>
      </form>
      {asking && <ConfirmPassword title="Trust this drive?" confirm="Trust this drive" onClose={() => setAsking(false)}
        description={<>Backups may write to it under the name <code>{name}</code>.</>}
        onConfirm={async (password) => { await api("POST", "/drives/trust-encrypted", { uuid: drive.uuid, name, key, mode, password }); await onDone(); }} />}
    </section>
  );
}
