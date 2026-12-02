import type { Drive, Ejected, PlanSummary, Run, Status } from "./types";

export type DriveSituation =
  | { kind: "ready"; drive: Drive }
  | { kind: "unknown"; drive: Drive }
  | { kind: "not-in-plan"; drive: Drive }
  | { kind: "ejected"; ejected: Ejected }
  | { kind: "none" };

/** What the dashboard should say about the drives for the selected plan. */
export function situation(status: Status, plan: PlanSummary | undefined): DriveSituation {
  const wanted = plan?.validation.plan?.target.trusted_drives ?? [];
  for (const name of wanted) {
    const drive = status.drives.find((d) => d.trustedName === name);
    if (drive) return { kind: "ready", drive };
  }
  const unknown = status.drives.find((d) => !d.trustedName);
  if (unknown) return { kind: "unknown", drive: unknown };
  if (status.drives[0]) return { kind: "not-in-plan", drive: status.drives[0] };
  if (status.ejected[0]) return { kind: "ejected", ejected: status.ejected[0] };
  return { kind: "none" };
}

/** The run whose outcome should fill the Backup screen, if any. */
export function runToShow(status: Status, dismissed: string): Run | null {
  const run = status.run;
  if (!run) return null;
  if (run.status === "running") return run;
  return run.id === dismissed ? null : run;
}
