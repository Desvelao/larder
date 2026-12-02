import { useEffect, useRef, useState } from "react";
import { api, message } from "../api";
import { day, time } from "../format";
import type { AuditEntry } from "../types";
import { ErrorText } from "../ui";

const page = 100;

/** The entries shown, and the filter they are the answer to. */
export interface Shown { q: string; entries: AuditEntry[]; more: boolean }

/** Adds a reply to what is shown. `before` is 0 for a filter's newest entries,
 * else the entry the older ones follow; a page that no longer fits is dropped. */
export function addPage(old: Shown | undefined, q: string, before: number, list: AuditEntry[]): Shown | undefined {
  const more = list.length === page;
  if (!before) return { q, entries: list, more };
  if (old?.q !== q || old.entries[old.entries.length - 1]?.id !== before) return old;
  return { q, entries: [...old.entries, ...list], more };
}

export function Audit() {
  const [q, setQ] = useState("");
  const [shown, setShown] = useState<Shown>();
  const [error, setError] = useState("");
  const latest = useRef(q);
  latest.current = q;
  const load = (before: number) =>
    api<AuditEntry[]>("GET", `/audit?q=${encodeURIComponent(q)}&before=${before}`).then((list) => {
      if (latest.current !== q) return; // the filter has changed since
      setShown((old) => addPage(old, q, before, list));
      setError("");
    }).catch((e) => { if (latest.current === q) setError(message(e)); });
  useEffect(() => {
    const timer = window.setTimeout(() => void load(0), 300);
    return () => window.clearTimeout(timer);
  }, [q]); // eslint-disable-line react-hooks/exhaustive-deps
  const entries = shown?.entries;
  return (
    <main>
      <div className="between" style={{ alignItems: "flex-end" }}>
        <div>
          <h1>Audit log</h1>
          <p style={{ marginTop: 6 }}>Sign-ins and every change, done or refused. Entries cannot be edited or removed here.</p>
        </div>
        <a className="button" href={`/api/audit/download?q=${encodeURIComponent(q)}`}>Download CSV</a>
      </div>
      <section className="card">
        <label className="field">Filter<input value={q} onChange={(e) => setQ(e.target.value)} placeholder="user, action, plan, drive…" /></label>
        <ErrorText text={error} />
        {!entries ? <p className="muted">Loading…</p> : entries.length === 0 ? <p className="muted">Nothing matches.</p> : (
          <div className="table"><table style={{ minWidth: 820 }}>
            <thead><tr><th>When</th><th>Who</th><th>Action</th><th>On</th><th>Outcome</th></tr></thead>
            <tbody>{entries.map((e) => (
              <tr key={e.id}>
                <td className="nowrap small">{day(e.at)} {time(e.at)}</td>
                <td className="small"><strong>{e.user || "—"}</strong><div className="muted">{e.device} {e.ip}</div></td>
                <td>{e.action}</td>
                <td className="small break">{e.target}{e.detail && <div className="muted">{e.detail}</div>}</td>
                <td className={`small ${e.outcome === "done" ? "" : "error"}`}>{e.outcome}</td>
              </tr>
            ))}</tbody>
          </table></div>
        )}
        {shown?.more && <div><button type="button" disabled={shown.q !== q}
          onClick={() => void load(shown.entries[shown.entries.length - 1].id)}>Older entries</button></div>}
      </section>
    </main>
  );
}
