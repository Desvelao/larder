import { useEffect, useMemo, useState } from "react";
import { api, useAction, useLoad } from "../api";
import { count, dateTime, duration, runSeconds } from "../format";
import type { Run } from "../types";
import { downloadURL, ErrorText, RunLog, RunPill } from "../ui";
import { RunTable } from "./Dashboard";

/** Runs per page; the server's default. */
const page = 200;

export function History({ selected }: { selected?: string }) {
  const runs = useLoad<Run[]>("/runs", 10000);
  // Every run seen, so that one pushed off the newest page by new runs stays
  // listed, with older pages added on request.
  const [seen, setSeen] = useState<Record<string, Run>>({});
  const [more, setMore] = useState<boolean>();
  const older = useAction();
  useEffect(() => {
    if (runs.data) setSeen((s) => ({ ...s, ...Object.fromEntries(runs.data!.map((r) => [r.id, r])) }));
  }, [runs.data]);
  const all = useMemo(() => runs.data && Object.values({ ...seen, ...Object.fromEntries(runs.data.map((r) => [r.id, r])) })
    .sort((a, b) => b.id.localeCompare(a.id)), [runs.data, seen]);
  const hasMore = more ?? runs.data?.length === page;
  const loadOlder = () => older.run(async () => {
    const last = all![all!.length - 1];
    const list = await api<Run[]>("GET", `/runs?before=${encodeURIComponent(last.id)}`);
    setSeen((s) => ({ ...s, ...Object.fromEntries(list.map((r) => [r.id, r])) }));
    setMore(list.length === page);
  });

  const listed = all?.find((r) => r.id === selected);
  // A link to a run beyond the pages loaded so far.
  const single = useLoad<Run>(selected && all && !listed ? `/runs/${encodeURIComponent(selected)}` : null);
  const run = listed ?? single.data;
  return (
    <main>
      <h1>History</h1>
      <ErrorText text={runs.error} />
      {selected && !run && single.error && (
        <section className="card">
          <div className="between"><h2>Run not found</h2><a href="#/history">Close</a></div>
          <p>There is no run <code className="break">{selected}</code>: {single.error}</p>
        </section>
      )}
      {run && (
        <section className="card">
          <div className="between">
            <h2>{run.planName} · {dateTime(run.startedAt)}</h2>
            <span className="row"><RunPill status={run.status} reason={run.reason} /><a href="#/history">Close</a></span>
          </div>
          <p>Drive <code>{run.driveName}</code> · started by {run.startedBy}{run.finishedAt && ` · took ${duration(runSeconds(run))}`} · {count(run.filesAdded)} added, {count(run.filesUpdated)} updated, {run.filesDeleted} deleted</p>
          {run.error && <p className="error">{run.error}</p>}
          <RunLog id={run.id} live={run.status === "running"} />
          <a href={downloadURL(run.id)}>Download log</a>
        </section>
      )}
      <section className="card">
        <RunTable runs={all} />
        <ErrorText text={older.error} />
        {hasMore && all && all.length > 0 && (
          <div><button type="button" disabled={older.busy} onClick={() => void loadOlder()}>Older runs</button></div>
        )}
      </section>
    </main>
  );
}
