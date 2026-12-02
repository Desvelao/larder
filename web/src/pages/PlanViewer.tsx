import { useState } from "react";
import { api, useAction, useLoad } from "../api";
import type { Estimate, PlanDocument, PlanSummary } from "../types";
import { ErrorText, Note } from "../ui";
import { DryRun } from "./PlanEditor";

/** Plans as operators see them: read, and check what a run would do. */
export function PlanViewer({ initial }: { initial?: string }) {
  const plans = useLoad<PlanSummary[]>("/plans");
  const [chosen, setChosen] = useState(initial ?? "");
  const id = chosen || plans.data?.[0]?.id;
  const doc = useLoad<PlanDocument>(id ? `/plans/${id}` : null);
  const [estimate, setEstimate] = useState<{ id: string; data: Estimate }>();
  const dry = useAction();
  return (
    <main>
      <Note icon="lock">Only an administrator can change plans.</Note>
      <ErrorText text={plans.error || doc.error || dry.error} />
      {plans.data?.length === 0 && <p className="muted">There are no plans yet.</p>}
      {id && (
        <>
          <div className="between" style={{ alignItems: "flex-end" }}>
            <label className="field"><span className="small muted">Plan</span>
              <select value={id} onChange={(e) => setChosen(e.target.value)}>
                {plans.data?.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
            </label>
            <button type="button" className="outline" disabled={dry.busy}
              onClick={() => void dry.run(async () => setEstimate({ id, data: await api<Estimate>("POST", `/plans/${id}/dryrun`) }))}>
              {dry.busy ? "Checking…" : "Dry run"}
            </button>
          </div>
          {estimate?.id === id && <DryRun estimate={estimate.data} />}
          {doc.data && !doc.data.validation.valid && <Note kind="bad">This plan is not valid: {doc.data.validation.errors[0]?.message}</Note>}
          <section className="card"><pre className="log" tabIndex={0} aria-label="Plan YAML">{doc.data?.yaml}</pre></section>
        </>
      )}
    </main>
  );
}
