import { useState } from "react";
import { bytes, count } from "./format";
import type { Estimate, StepEstimate } from "./types";
import { Note } from "./ui";

export function totals(steps: StepEstimate[]) {
  return steps.reduce((t, s) => ({ added: t.added + s.added, updated: t.updated + s.updated }), { added: 0, updated: 0 });
}

/** What a run would write, step by step, with the files behind the counts. */
export function Changes({ estimate }: { estimate: Estimate }) {
  const [open, setOpen] = useState<number>();
  const shown = open === undefined ? undefined : estimate.steps[open];
  const removals = estimate.steps.flatMap((s) => s.removals ?? []);
  // Custom actions, and custom steps that cannot estimate, report no numbers.
  const noData = (s: StepEstimate) => s.type === "verify" || s.type.startsWith("container_") || s.type.startsWith("maintenance_") ||
    (s.type.startsWith("custom:") && s.added + s.updated + s.bytes === 0);
  return (
    <>
      <div className="table"><table style={{ minWidth: 520 }}>
        <thead><tr><th>Step</th><th>To add</th><th>To update</th><th>About</th><th>Note</th><th><span className="sr">Files</span></th></tr></thead>
        <tbody>{estimate.steps.map((s, i) => (
          <tr key={s.name}>
            <td>{s.name}</td>
            <td>{noData(s) ? "—" : count(s.added)}</td>
            <td>{noData(s) ? "—" : count(s.updated)}</td>
            <td>{noData(s) ? "—" : bytes(s.bytes)}</td>
            <td>{s.note}</td>
            <td className="actions">{s.changes.length > 0 && (
              <button type="button" className="link" aria-expanded={open === i} onClick={() => setOpen(open === i ? undefined : i)}>
                {open === i ? "Hide files" : "Show files"}
              </button>
            )}</td>
          </tr>
        ))}</tbody>
      </table></div>
      {shown && (
        <div>
          <ul className="files" aria-label={`Files in ${shown.name}`} tabIndex={0}>
            {shown.changes.map((c) => (
              <li key={c.path}>
                <span className={`pill ${c.action === "add" ? "" : "warn"}`}>{c.action === "add" ? "Add" : "Update"}</span>
                <span className="mono break">{c.path}</span>
                <span className="muted small">{bytes(c.bytes)}</span>
              </li>
            ))}
          </ul>
          {shown.truncated && <p className="small muted">Showing the first {count(shown.changes.length)} of {count(shown.added + shown.updated)} files.</p>}
        </div>
      )}
      {removals.length > 0 && (
        <Note kind="warn">
          If the whole run succeeds, retention deletes {count(removals.length)} old dump(s):
          <ul className="mono small break">{removals.map((r) => <li key={r}>{r}</li>)}</ul>
        </Note>
      )}
      <p className="small muted">
        {removals.length > 0 ? "Only those old dumps are deleted." : "Nothing would be deleted."} Files that are newer on the drive are left as they are.
      </p>
    </>
  );
}
