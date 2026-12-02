import { createContext, useContext, useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { api, message, useAction } from "./api";
import type { LogChunk } from "./log";
import type { Health } from "./types";

/** Whether the signed-in user is an administrator. The server enforces it;
 * this only hides what would be refused. */
export const AdminContext = createContext(false);
export const useAdmin = () => useContext(AdminContext);

const paths: Record<string, ReactNode> = {
  server: <><rect x="3" y="4" width="18" height="7" rx="1.5" /><rect x="3" y="13" width="18" height="7" rx="1.5" /><path d="M7 7.5h.01M7 16.5h.01" /></>,
  usbOk: <><path d="M8 3h8v5H8z" /><rect x="5" y="8" width="14" height="13" rx="2" /><path d="M9 14l2 2 4-4" /></>,
  usb: <><path d="M8 3h8v5H8z" /><rect x="5" y="8" width="14" height="13" rx="2" /></>,
  usbNew: <><path d="M8 3h8v5H8z" /><rect x="5" y="8" width="14" height="13" rx="2" /><path d="M12 12v4M12 18.5h.01" /></>,
  check: <path d="M5 12l5 5 9-10" />,
  checkCircle: <><circle cx="12" cy="12" r="9" /><path d="M8 12l3 3 5-6" /></>,
  cross: <><circle cx="12" cy="12" r="9" /><path d="M9 9l6 6M15 9l-6 6" /></>,
  warn: <><path d="M12 3l10 18H2z" /><path d="M12 10v5M12 18h.01" /></>,
  backup: <><path d="M12 4v11" /><path d="M7 10l5 5 5-5" /><path d="M4 20h16" /></>,
  eject: <><path d="M12 5l7 8H5z" /><path d="M5 18h14" /></>,
  shield: <path d="M12 3l8 3v6c0 4.5-3.4 8.2-8 9-4.6-.8-8-4.5-8-9V6z" />,
  lock: <><rect x="4" y="10" width="16" height="11" rx="2" /><path d="M8 10V7a4 4 0 0 1 8 0v3" /></>,
  plug: <><path d="M9 3v4M15 3v4" /><rect x="6" y="7" width="12" height="8" rx="2" /><path d="M12 15v6" /></>,
  laptop: <><rect x="3" y="4" width="18" height="12" rx="2" /><path d="M2 20h20" /></>,
  waiting: <circle cx="12" cy="12" r="9" strokeDasharray="3 3" />,
  running: <><circle cx="12" cy="12" r="9" opacity=".25" /><path d="M12 3a9 9 0 0 1 9 9" /></>,
};

export function Icon({ name, size = 20, label }: { name: string; size?: number; label?: string }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"
      strokeLinecap="round" strokeLinejoin="round" {...(label ? { role: "img", "aria-label": label } : { "aria-hidden": true })}>
      {paths[name]}
    </svg>
  );
}

export function Brand() {
  return (
    <div className="brand">
      <span style={{ color: "var(--accent)", display: "flex" }}><Icon name="server" size={28} /></span>
      <strong>{__APP_NAME__}</strong>
    </div>
  );
}

export function Note({ kind = "", icon, children }: { kind?: "" | "warn" | "bad" | "ok"; icon?: string; children: ReactNode }) {
  return (
    <div className={`note ${kind}`} role={kind ? "status" : undefined}>
      {icon && <Icon name={icon} size={18} />}<div>{children}</div>
    </div>
  );
}

export function ErrorText({ text }: { text?: string }) {
  return text ? <p className="error" role="alert">{text}</p> : null;
}

export function PasswordField({ label, value, onChange, auto = "current-password", minLength }: {
  label: string; value: string; onChange: (v: string) => void; auto?: string; minLength?: number;
}) {
  return (
    <label className="field">{label}
      <input type="password" autoComplete={auto} required minLength={minLength} value={value} onChange={(e) => onChange(e.target.value)} />
    </label>
  );
}

/**
 * Asks for the signed-in user's password in a modal before a protected action.
 * It stays open on errors. Mount it to open it; the password dies with it.
 */
export function ConfirmPassword({ title, description, confirm, danger, onConfirm, onClose, children }: {
  title: string; description: ReactNode; confirm: string; danger?: boolean;
  onConfirm: (password: string) => Promise<unknown>; onClose: () => void;
  /** Fields asked for together with the password. */
  children?: ReactNode;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useId();
  const [password, setPassword] = useState("");
  const action = useAction();
  useEffect(() => {
    const opener = document.activeElement as HTMLElement | null;
    if (!dialog.current!.open) dialog.current!.showModal();
    return () => opener?.focus();
  }, []);
  return (
    <dialog ref={dialog} className="modal" aria-labelledby={heading} onClose={onClose}
      onCancel={(e) => { e.preventDefault(); if (!action.busy) onClose(); }}>
      <form onSubmit={(e) => {
        e.preventDefault();
        void action.run(() => onConfirm(password)).then((ok) => { if (ok) onClose(); });
      }}>
        <h2 id={heading}>{title}</h2>
        <p>{description}</p>
        {children}
        <PasswordField label="Your password" value={password} onChange={setPassword} />
        <ErrorText text={action.error} />
        <div className="row end">
          <button type="button" disabled={action.busy} onClick={onClose}>Cancel</button>
          <button type="submit" className={danger ? "primary destructive" : "primary"} disabled={action.busy}>{confirm}</button>
        </div>
      </form>
    </dialog>
  );
}

/** A card with a form whose change is confirmed with your password in a modal. */
export function PasswordForm({ title, submit, description, onConfirm, children }: {
  title: string; submit: string; description: string; onConfirm: (password: string) => Promise<unknown>; children: ReactNode;
}) {
  const [asking, setAsking] = useState(false);
  const [done, setDone] = useState(false);
  return (
    <section className="card">
      <h2>{title}</h2>
      <form className="inline" onSubmit={(e: FormEvent) => {
        e.preventDefault();
        setDone(false);
        setAsking(true);
      }}>
        {children}
        <button type="submit" className="primary">{submit}</button>
      </form>
      {asking && <ConfirmPassword title={title} description={description} confirm={submit} onClose={() => setAsking(false)}
        onConfirm={async (password) => { await onConfirm(password); setDone(true); }} />}
      {done && <Note kind="ok">Saved.</Note>}
    </section>
  );
}

const statusPill: Record<string, [string, string]> = {
  completed: ["", "Completed"], running: ["grey", "Running"], failed: ["bad", "Failed"],
  stopped: ["warn", "Stopped"], interrupted: ["bad", "Interrupted"],
};
const reasons: Record<string, string> = {
  drive_unplugged: "drive unplugged", not_enough_space: "not enough space", read_only: "read-only drive",
  step_failed: "a step failed", no_drive: "drive problem", no_hard_links: "drive cannot keep snapshots",
  not_restored: "an app needs attention", runner_shutdown: "system restarted",
};

export function RunPill({ status, reason }: { status: string; reason?: string }) {
  const [kind, text] = statusPill[status] ?? ["grey", status];
  return <span className={`pill ${kind}`}>{text}{status !== "stopped" && reason && reasons[reason] ? ` · ${reasons[reason]}` : ""}</span>;
}

/** Whether a scrolled box shows its end, give or take a couple of lines. */
export const isAtEnd = (el: { scrollHeight: number; scrollTop: number; clientHeight: number }) =>
  el.scrollHeight - el.scrollTop - el.clientHeight < 40;

/** Shows the log of a run or job, following it while `live`. */
export function RunLog({ id, live, source = "runs" }: { id: string; live: boolean; source?: "runs" | "jobs" }) {
  const [text, setText] = useState("");
  const [state, setState] = useState<{ loaded?: boolean; error?: string; cut?: boolean }>({});
  const [attempt, setAttempt] = useState(0);
  const box = useRef<HTMLPreElement>(null);
  // Follows new lines only while the reader is at the end.
  const atEnd = useRef(true);
  useEffect(() => { atEnd.current = true; }, [id, source]);
  useEffect(() => {
    const el = box.current;
    if (el && live && atEnd.current) el.scrollTop = el.scrollHeight;
  }, [text, live]);
  useEffect(() => {
    let offset = 0, stopped = false, timer: number | undefined;
    setText("");
    setState({});
    let length = 0;
    const tick = async () => {
      try {
        const chunk = await api<LogChunk>("GET", `/${source}/${id}/log?offset=${offset}`);
        if (stopped) return;
        offset = chunk.offset;
        length += chunk.text.length;
        if (chunk.text) setText((t) => (t + chunk.text).slice(-shownLog));
        setState({ loaded: true, cut: length > shownLog });
        if (live || chunk.text) timer = window.setTimeout(tick, chunk.text && !live ? 0 : 1500);
      } catch (e) {
        if (stopped) return;
        setState((s) => ({ ...s, error: message(e) }));
        if (live) timer = window.setTimeout(tick, 3000);
      }
    };
    void tick();
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [id, live, source, attempt]);
  return (
    <>
      {state.cut && <p className="small muted">Only the end of a long log is shown{source === "runs" && <>; <a href={downloadURL(id)}>download all of it</a></>}.</p>}
      <pre className="log" tabIndex={0} aria-label="Run log" ref={box}
        onScroll={(e) => { atEnd.current = isAtEnd(e.currentTarget); }}>{text || logPlaceholder(live, state)}</pre>
      {state.error && (
        <p className="error" role="alert">The log could not be loaded: {state.error}{" "}
          {live ? "Trying again…" : <button type="button" className="link" onClick={() => setAttempt((n) => n + 1)}>Try again</button>}
        </p>
      )}
    </>
  );
}

/** How many characters of a log are kept on screen. */
const shownLog = 100_000;

/** What an empty log box says. */
export function logPlaceholder(live: boolean, state: { loaded?: boolean; error?: string }): string {
  if (state.error && !live) return "No log to show.";
  return state.loaded && !live ? "No log." : "Waiting for the log…";
}

const healthPill: Record<string, [string, string]> = {
  ok: ["", "Healthy"], warning: ["warn", "Check drive"], failing: ["bad", "Failing"], unknown: ["grey", "Health unknown"],
};

export function HealthPill({ health }: { health?: Health }) {
  if (!health) return <span className="pill grey">Checking health…</span>;
  const [kind, text] = healthPill[health.status];
  return (
    <span className={`pill ${kind}`} title={health.reasons.join("; ")}>
      {text}{health.temperatureC !== undefined && ` · ${health.temperatureC} °C`}
    </span>
  );
}

/** A warning for a drive whose health needs attention; nothing otherwise. */
export function HealthWarning({ health }: { health?: Health }) {
  if (health?.status !== "failing" && health?.status !== "warning") return null;
  return (
    <Note kind={health.status === "failing" ? "bad" : "warn"} icon="warn">
      <strong>{health.status === "failing" ? "This drive may be failing." : "Keep an eye on this drive."}</strong>{" "}
      {health.reasons.join("; ")}.{health.status === "failing" && " Back up to a different drive."}
    </Note>
  );
}

export const downloadURL = (id: string) => `/api/runs/${id}/log/download`;

/** Stands in for a page whose first load is pending, or failed and may be tried again. */
export function Loading({ error, retry }: { error?: string; retry: () => unknown }) {
  if (!error) return <p className="muted">Loading…</p>;
  return <div className="row"><button type="button" onClick={() => void retry()}>Try again</button></div>;
}
