import { api, useAction } from "./api";
import type { AutoState, Plan, Status, TrustedDrive } from "./types";
import { ErrorText, Icon, Note, useAdmin } from "./ui";

export const saveDrive = (d: TrustedDrive, change: { location?: string; remindAfterDays?: number | null }) =>
  api("POST", "/drives/settings", {
    name: d.name,
    location: change.location ?? d.location ?? "",
    remindAfterDays: change.remindAfterDays === undefined ? (d.remindAfterDays ?? null) : change.remindAfterDays,
  });

/** What is due, shown only here: nothing is sent anywhere. */
export function Reminders({ status, reload }: { status: Status; reload: () => Promise<void> }) {
  const action = useAction();
  const admin = useAdmin();
  if (!status.reminders.length) return null;
  return (
    <section className="card warn" aria-labelledby="due-h">
      <h2 id="due-h">Reminders</h2>
      <ul className="list">
        {status.reminders.map((r) => {
          const drive = status.trusted.find((d) => d.name === r.drive);
          return (
            <li key={r.message}>
              <span style={{ color: "var(--warn)", display: "flex" }}><Icon name="warn" /></span>
              <span className="grow">{r.message}</span>
              {r.kind === "dump" && <a href="#/health">Health</a>}
              {r.kind === "returned" && drive && admin && (
                <button type="button" className="outline" disabled={action.busy}
                  onClick={() => void action.run(async () => { await saveDrive(drive, { location: "local" }); await reload(); })}>
                  Mark {drive.name} as local
                </button>
              )}
              {(r.kind === "swap" || r.kind === "all_local") && <a href="#/devices">Drive rotation</a>}
              {r.kind === "plan" && <a href={`#/plan/${r.plan}`}>View plan</a>}
            </li>
          );
        })}
      </ul>
      <ErrorText text={action.error} />
    </section>
  );
}

const autoTitles: Record<AutoState["state"], string> = {
  waiting: "Plug-and-go is waiting", running: "Plug-and-go is backing up", ejected: "Plug-and-go finished",
  finished: "Plug-and-go finished", failed: "Plug-and-go did not complete", skipped: "Plug-and-go did not start",
};

/** What plug-and-go is doing, or why it did nothing. */
export function AutoNotes({ status }: { status: Status }) {
  return (
    <>
      {status.auto
        .filter((a) => a.state === "waiting" || a.state === "skipped" || a.state === "failed")
        .map((a) => (
          <Note key={a.uuid} kind={a.state === "failed" ? "bad" : "warn"} icon="plug">
            <strong>{autoTitles[a.state]}</strong> for <code>{a.driveName}</code>{a.message && `: ${a.message}`}
            {a.runId && <> · <a href={`#/history/${a.runId}`}>View log</a></>}
          </Note>
        ))}
    </>
  );
}

export function plugAndGoText(plan?: Plan) {
  const auto = plan?.plug_and_go;
  if (!auto?.drives?.length) return "";
  const eject = { on_success: "ejects it after a successful backup", always: "ejects it afterwards", never: "leaves it connected" }[auto.eject];
  return `Starts by itself when ${auto.drives.join(" or ")} is plugged in, and ${eject}.`;
}
