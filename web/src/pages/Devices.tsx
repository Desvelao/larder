import { useState } from "react";
import { api, useAction, useLoad } from "../api";
import { saveDrive } from "../automation";
import { EncryptDrive, NewEncryptedDrive, Unlock } from "../encryption";
import { ago, bytes, day } from "../format";
import type { Device, Drive, PlanSummary, Status, TrustedDrive } from "../types";
import { ConfirmPassword, ErrorText, HealthPill, HealthWarning, Icon, useAdmin } from "../ui";

export function Devices({ status, reload, tls }: { status?: Status; reload: () => Promise<void>; tls: boolean }) {
  const plans = useLoad<PlanSummary[]>("/plans");
  const admin = useAdmin();
  const [ignored, setIgnored] = useState<string[]>([]);
  const unknown = status?.drives.filter((d) => !d.trustedName && !ignored.includes(d.uuid)) ?? [];
  const changed = async () => { await reload(); await plans.reload(); };
  return (
    <main>
      <div>
        <h1>Trusted devices</h1>
        <p style={{ marginTop: 6, maxWidth: 720, lineHeight: 1.5 }}>Backups only ever write to drives on this list, matched by file-system UUID.
          Browsers listed below are the only ones allowed to use this panel.</p>
      </div>
      {admin && unknown.map((d) => {
        const Card = d.encrypted ? NewEncryptedDrive : NewDrive;
        return <Card key={d.uuid} drive={d} onIgnore={() => setIgnored([...ignored, d.uuid])} onDone={changed} />;
      })}
      {admin && status?.drives.filter((d) => d.locked && d.trustedName).map((d) => (
        <section key={d.uuid} className="card attention"><h2>Locked drive</h2><Unlock drive={d} reload={changed} /></section>
      ))}
      <Drives status={status} plans={plans.data ?? []} onChange={changed} />
      {admin && status && status.trusted.length > 0 && <Rotation status={status} onChange={changed} />}
      {admin && <EncryptDrive onDone={changed} />}
      <Clients tls={tls} />
    </main>
  );
}

const slug = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 40) || "usb-drive";

function NewDrive({ drive, onIgnore, onDone }: { drive: Drive; onIgnore: () => void; onDone: () => Promise<void> }) {
  const [name, setName] = useState(slug(drive.label));
  const [asking, setAsking] = useState(false);
  const [acceptRisk, setAcceptRisk] = useState(false);
  const failing = drive.health?.status === "failing";
  return (
    <section className="card attention">
      <div className="title">
        <div className="badge warn"><Icon name="usbNew" size={26} /></div>
        <div className="text">
          <h2 style={{ fontSize: 20 }}>New drive detected</h2>
          <p>{drive.label || "No label"} · {bytes(drive.sizeBytes)} · {drive.filesystem} · <code className="break">UUID {drive.uuid}</code></p>
        </div>
      </div>
      <div className="row"><HealthPill health={drive.health} />
        {drive.health?.status === "unknown" && <span className="small muted">{drive.health.reasons.join("; ")}</span>}</div>
      <HealthWarning health={drive.health} />
      <form className="inline" onSubmit={(e) => { e.preventDefault(); setAsking(true); }}>
        <label className="field">Name (used in plans)
          <input className="mono" required pattern="[a-z0-9][a-z0-9\-]{0,39}" title="Lower-case letters, digits and dashes" value={name} onChange={(e) => setName(e.target.value)} />
        </label>
        <div className="row">
          <button type="button" onClick={onIgnore}>Ignore</button>
          <button type="submit" className="primary" disabled={failing && !acceptRisk}>Trust this drive</button>
        </div>
        {failing && (
          <label className="check" style={{ flexBasis: "100%" }}>
            <input type="checkbox" checked={acceptRisk} onChange={(e) => setAcceptRisk(e.target.checked)} />
            I understand that this drive may lose data, and want to trust it anyway
          </label>
        )}
      </form>
      {asking && <ConfirmPassword title="Trust this drive?" confirm="Trust this drive" onClose={() => setAsking(false)}
        description={<>Backups may write to <strong>{drive.label || "this drive"}</strong> ({bytes(drive.sizeBytes)}) under the name <code>{name}</code>.</>}
        onConfirm={async (password) => { await api("POST", "/drives/trust", { uuid: drive.uuid, name, password, acceptRisk: failing && acceptRisk }); await onDone(); }} />}
      <p className="small muted">Trusting a drive never formats or changes it. Add its name to a plan’s <code>trusted_drives</code> to use it.</p>
    </section>
  );
}

function Drives({ status, plans, onChange }: { status?: Status; plans: PlanSummary[]; onChange: () => Promise<void> }) {
  const admin = useAdmin();
  const [renaming, setRenaming] = useState<TrustedDrive>();
  const [newName, setNewName] = useState("");
  const [asking, setAsking] = useState(false);
  const action = useAction();
  const usedBy = (name: string) => plans.filter((p) => p.validation.plan?.target.trusted_drives?.includes(name)).map((p) => p.name);
  return (
    <section className="card">
      <h2>Backup drives</h2>
      {status && status.trusted.length === 0 && <p className="muted">No trusted drives yet. Plug in a prepared USB drive and trust it here.</p>}
      {!!status?.trusted.length && (
        <div className="table"><table style={{ minWidth: 1080 }}>
          <thead><tr><th>Name</th><th>UUID</th><th>Size</th><th>Used by plans</th><th>Last backup</th><th>Location</th><th>Remind after</th><th>Status</th><th><span className="sr">Actions</span></th></tr></thead>
          <tbody>
            {status.trusted.map((d) => {
              const last = status.lastByDrive[d.uuid];
              return (
                <tr key={d.uuid}>
                  <td><div className="mono">{d.name}</div><div className="small muted">{d.label} · {d.filesystem}</div>
                    {d.encryption && <div className="small muted">Encrypted · key {d.encryption === "stored" ? "kept on the server" : "typed each time"}</div>}</td>
                  <td className="mono small break">{d.uuid}</td>
                  <td>{bytes(d.sizeBytes)}</td>
                  <td className="small">{usedBy(d.name).join(", ") || "—"}</td>
                  <td className="small">{last ? day(last.startedAt) : "Never"}</td>
                  <td>
                    <select aria-label={`Location of ${d.name}`} value={d.location ?? ""} disabled={action.busy || !admin}
                      onChange={(e) => void action.run(async () => { await saveDrive(d, { location: e.target.value }); await onChange(); })}>
                      <option value="">Not recorded</option><option value="local">Local</option><option value="offsite">Offsite</option>
                    </select>
                  </td>
                  <td className="small nowrap">
                    <input type="number" min={0} max={3650} disabled={!admin} aria-label={`Remind after days for ${d.name}`} title="Days; 0 never reminds. Empty uses 30, or 90 offsite."
                      key={`${d.name}-${d.remindAfterDays}`} defaultValue={d.remindAfterDays ?? ""} placeholder={String(status.driveAges[d.uuid]?.limitDays ?? 30)}
                      onKeyDown={(e) => { if (e.key === "Enter") e.currentTarget.blur(); }}
                      onBlur={(e) => {
                        const value = e.target.value === "" ? null : Number(e.target.value);
                        if (value !== (d.remindAfterDays ?? null) && e.target.validity.valid) {
                          void action.run(async () => { await saveDrive(d, { remindAfterDays: value }); await onChange(); });
                        }
                      }} /> days
                  </td>
                  <td>
                    <span className={`pill ${d.connected ? "" : "grey"}`}>{d.connected ? "Connected" : "Not connected"}</span>
                    {d.connected && <div style={{ marginTop: 6 }}><HealthPill health={status.drives.find((x) => x.uuid === d.uuid)?.health} /></div>}
                  </td>
                  <td className="actions">
                    {d.connected && <button type="button" className="link" disabled={action.busy}
                      onClick={() => void action.run(async () => { await api("POST", "/drives/eject", { uuid: d.uuid }); await onChange(); })}>Eject</button>}
                    {admin && <>
                    <button type="button" className="link" onClick={() => { setRenaming(d); setNewName(d.name); }}>Rename</button>
                    <button type="button" className="link danger" onClick={() => {
                      const used = usedBy(d.name);
                      const warning = used.length ? ` The plan(s) ${used.join(", ")} will stop validating.` : "";
                      const key = d.encryption === "stored" ? " Its stored key is deleted too: only the printed recovery key will open it." : "";
                      if (window.confirm(`Remove ${d.name} from the trusted drives? Its files are not touched.${warning}${key}`)) {
                        void action.run(async () => { await api("POST", "/drives/remove", { name: d.name }); await onChange(); });
                      }
                    }}>Remove</button>
                    </>}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table></div>
      )}
      {renaming && (
        <form className="inline" onSubmit={(e) => { e.preventDefault(); setAsking(true); }}>
          <label className="field">New name for {renaming.name}
            <input className="mono" required pattern="[a-z0-9][a-z0-9\-]{0,39}" title="Lower-case letters, digits and dashes" value={newName} onChange={(e) => setNewName(e.target.value)} />
          </label>
          <div className="row">
            <button type="button" onClick={() => setRenaming(undefined)}>Cancel</button>
            <button type="submit" className="primary">Rename</button>
          </div>
        </form>
      )}
      {renaming && asking && <ConfirmPassword title={`Rename ${renaming.name}?`} confirm="Rename" onClose={() => setAsking(false)}
        description={<>It will be called <code>{newName}</code>. Plans that use the old name will stop validating.</>}
        onConfirm={async (password) => {
          await api("POST", "/drives/rename", { name: renaming.name, newName, password });
          setRenaming(undefined);
          await onChange();
        }} />}
      <ErrorText text={action.error} />
      <p className="small muted">Removing a drive from the list doesn’t touch its files. A plan that still names it won’t validate.</p>
    </section>
  );
}

/** Which drives are local (kept with the server) and which are kept elsewhere. */
function Rotation({ status, onChange }: { status: Status; onChange: () => Promise<void> }) {
  const action = useAction();
  const groups = [["local", "Local", "offsite", "Took it offsite"], ["offsite", "Offsite", "local", "Brought it back"], ["", "Not recorded", "local", "It is local"]] as const;
  return (
    <section className="card">
      <h2>Drive rotation</h2>
      <p className="small muted">Local drives stay with the server; offsite drives are kept at another address, safe from a fire, flood or theft there. Keep at least one offsite. Record each move here; the Backup screen reminds you when it is time to swap.</p>
      <div className="rotation">
        {groups.map(([where, title, to, label]) => {
          const drives = status.trusted.filter((d) => (d.location ?? "") === where);
          if (where === "" && drives.length === 0) return null;
          return (
            <div key={title}>
              <h3>{title}</h3>
              {drives.length === 0 && <span className="small muted">No drive</span>}
              {drives.map((d) => {
                const age = status.driveAges[d.uuid];
                return (
                  <div key={d.uuid} className="between">
                    <span>
                      <code>{d.name}</code>
                      <span className="small muted" style={{ display: "block" }}>
                        {d.locationSince && `since ${day(d.locationSince)} · `}
                        {age?.lastBackup ? `backup ${age.days === 0 ? "today" : `${age.days} day(s) old`}` : "never backed up"}
                      </span>
                    </span>
                    {age?.due && <span className="pill warn">Overdue</span>}
                    <button type="button" disabled={action.busy}
                      onClick={() => void action.run(async () => { await saveDrive(d, { location: to }); await onChange(); })}>{label}</button>
                  </div>
                );
              })}
            </div>
          );
        })}
      </div>
      <ErrorText text={action.error} />
    </section>
  );
}

function Clients({ tls }: { tls: boolean }) {
  const devices = useLoad<Device[]>("/devices", 10000);
  const action = useAction();
  return (
    <section className="card">
      <h2>Browsers</h2>
      <ErrorText text={action.error || devices.error} />
      <ul className="list">
        {devices.data?.map((d) => (
          <li key={d.id}>
            <div className="tile-icon"><Icon name="laptop" size={22} /></div>
            <div className="grow">
              <strong>{d.name}{d.current && " (this one)"}</strong>
              <div className="small muted">Signed in {day(d.created)} · {d.username} · {d.ip}</div>
            </div>
            <span className="small muted">{ago(d.lastSeen)}</span>
            <button type="button" className="link danger" disabled={action.busy} onClick={() => {
              if (!window.confirm(d.current ? "Revoke this browser? You will be signed out." : `Revoke ${d.name}?`)) return;
              void action.run(async () => { await api("DELETE", `/devices/${d.id}`); await devices.reload(); });
            }}>Revoke</button>
          </li>
        ))}
      </ul>
      {tls && <p className="small muted">To remove browser certificate warnings, install the <a href="/ca.crt">server certificate</a> on each device.</p>}
    </section>
  );
}
