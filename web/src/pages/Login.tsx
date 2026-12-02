import { useState } from "react";
import { api, useAction } from "../api";
import type { SessionInfo } from "../types";
import { Brand, ErrorText, Icon, PasswordField } from "../ui";

export function Login({ info, onDone }: { info: SessionInfo; onDone: () => void }) {
  const setup = info.setupRequired;
  const [username, setUsername] = useState(setup ? "admin" : "");
  const [password, setPassword] = useState("");
  const [repeat, setRepeat] = useState("");
  const [remember, setRemember] = useState(true);
  const action = useAction();
  return (
    <div className="login">
      <div>
        <Brand />
        <form className="card" onSubmit={(e) => {
          e.preventDefault();
          void action.run(async () => {
            if (setup && password !== repeat) throw new Error("The two passwords do not match.");
            await api("POST", setup ? "/setup" : "/login", { username, password, remember });
            onDone();
          });
        }}>
          <h1>{setup ? "Create the admin account" : "Sign in"}</h1>
          {setup && <p className="muted">This is the first visit. Choose the account that manages backups.</p>}
          <label className="field">Username
            <input autoComplete="username" required value={username} onChange={(e) => setUsername(e.target.value)} />
          </label>
          <PasswordField label={setup ? "Password (at least 10 characters)" : "Password"} value={password} onChange={setPassword}
            auto={setup ? "new-password" : "current-password"} />
          {setup && <PasswordField label="Repeat password" value={repeat} onChange={setRepeat} auto="new-password" />}
          <label className="check">
            <input type="checkbox" checked={remember} onChange={(e) => setRemember(e.target.checked)} />
            Keep me signed in on this device
          </label>
          <ErrorText text={action.error} />
          <button className="primary big" type="submit" disabled={action.busy}>{setup ? "Create account" : "Sign in"}</button>
        </form>
        <p className="note" style={{ background: "none", padding: "0 4px" }}>
          <Icon name="lock" size={18} />
          <span>This panel only answers on your home network
            {info.subnets?.length === 1 && <> (<code>{info.subnets[0]}</code>)</>}. It is never reachable from the internet.</span>
        </p>
      </div>
    </div>
  );
}
