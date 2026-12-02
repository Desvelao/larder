import { useState } from "react";
import { api, useLoad } from "../api";
import { day } from "../format";
import { ExportConfig, ImportConfig } from "../configTransfer";
import type { Role, SessionInfo } from "../types";
import { ConfirmPassword, ErrorText, PasswordField, PasswordForm } from "../ui";

interface User { id: number; username: string; role: Role; created: string }

const roles: Record<Role, string> = { admin: "Administrator", operator: "Operator" };

/** Server settings, for administrators. Your own password is under Account. */
export function Settings({ info }: { info: SessionInfo }) {
  const users = useLoad<User[]>("/users");
  const [name, setName] = useState("");
  const [userPassword, setUserPassword] = useState("");
  const [subnets, setSubnets] = useState((info.subnets ?? []).join(", "));
  const [deleting, setDeleting] = useState<User>();
  const [role, setRole] = useState<Role>("operator");
  const [changing, setChanging] = useState<{ user: User; role: Role }>();
  const [resetId, setResetId] = useState("");
  const [resetPassword, setResetPassword] = useState("");
  const others = users.data?.filter((u) => u.id !== info.user!.id) ?? [];
  const resetUser = others.find((u) => String(u.id) === resetId);
  return (
    <main className="narrow">
      <h1>Settings</h1>
      <p className="muted">Settings of this server. To change your own password, open <a href="#/account">your account</a>.</p>
      <section className="card">
        <h2>Users</h2>
        <ErrorText text={users.error} />
        <ul className="list">
          {users.data?.map((u) => (
            <li key={u.id}>
              <div className="grow"><strong>{u.username}</strong><div className="small muted">added {day(u.created)}</div></div>
              <select aria-label={`Role of ${u.username}`} value={u.role} onChange={(e) => setChanging({ user: u, role: e.target.value as Role })}>
                {Object.entries(roles).map(([v, name]) => <option key={v} value={v}>{name}</option>)}
              </select>
              {u.id !== info.user!.id && <button type="button" className="link danger" onClick={() => setDeleting(u)}>Delete</button>}
            </li>
          ))}
        </ul>
        {deleting && <ConfirmPassword danger title={`Delete user ${deleting.username}?`} confirm="Delete user"
          description="They are signed out of every browser and phone at once." onClose={() => setDeleting(undefined)}
          onConfirm={async (password) => {
            await api("POST", `/users/${deleting.id}/delete`, { password });
            await users.reload();
          }} />}
        {changing && <ConfirmPassword title={`Make ${changing.user.username} ${changing.role === "admin" ? "an administrator" : "an operator"}?`}
          confirm="Change role" description="It applies at once." onClose={() => setChanging(undefined)}
          onConfirm={async (password) => {
            await api("POST", `/users/${changing.user.id}/role`, { role: changing.role, password });
            await users.reload();
          }} />}
        <p className="small muted">Operators can start and stop backups, eject, check backups and see status, plans and history. They cannot
          change plans, trust drives, restore files or change settings.</p>
      </section>
      <PasswordForm title="Add a user" submit="Add user" description={`Confirm that you want to add ${name} as ${role === "admin" ? "an administrator" : "an operator"}.`}
        onConfirm={async (password) => {
          await api("POST", "/users", { username: name, password: userPassword, role, adminPassword: password });
          setName(""); setUserPassword("");
          await users.reload();
        }}>
        <label className="field">Username
          <input required pattern="[A-Za-z0-9][A-Za-z0-9._\-]{0,31}" title="Letters, digits, dot, dash and underscore (up to 32)"
            value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />
        </label>
        <PasswordField label="Their password (10+ characters)" value={userPassword} onChange={setUserPassword} auto="new-password" minLength={10} />
        <label className="field">Role
          <select value={role} onChange={(e) => setRole(e.target.value as Role)}>
            {Object.entries(roles).map(([v, name]) => <option key={v} value={v}>{name}</option>)}
          </select>
        </label>
      </PasswordForm>
      {others.length > 0 && (
        <PasswordForm title="Reset a forgotten password" submit="Set password"
          description={`${resetUser?.username ?? "They"} will be signed out of every browser and phone. Tell them the new password in person.`}
          onConfirm={async (password) => {
            await api("POST", `/users/${resetId}/password`, { new: resetPassword, password });
            setResetPassword("");
          }}>
          <label className="field">User
            <select required value={resetId} onChange={(e) => setResetId(e.target.value)}>
              <option value="">Choose…</option>
              {others.map((u) => <option key={u.id} value={u.id}>{u.username}</option>)}
            </select>
          </label>
          <PasswordField label="New password (10+ characters)" value={resetPassword} onChange={setResetPassword} auto="new-password" minLength={10} />
        </PasswordForm>
      )}
      <PasswordForm title="Home network" submit="Save network" description={`Only these networks will be able to open the panel: ${subnets}`}
        onConfirm={(password) => api("POST", "/settings", { subnets, password })}>
        <label className="field">Allowed networks (comma separated)<input className="mono" required value={subnets} onChange={(e) => setSubnets(e.target.value)} /></label>
      </PasswordForm>
      <ExportConfig />
      <ImportConfig onDone={users.reload} />
    </main>
  );
}
