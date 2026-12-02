import { useState } from "react";
import { api } from "../api";
import { useInstall } from "../install";
import type { SessionInfo } from "../types";
import { Note, PasswordField, PasswordForm } from "../ui";

/** What belongs to the signed-in person and this device, not the server. */
export function Account({ info }: { info: SessionInfo }) {
  const [next, setNext] = useState("");
  const user = info.user!;
  return (
    <main className="narrow">
      <h1>Account</h1>
      <p className="muted">Signed in as <strong>{user.username}</strong>, {user.role === "admin" ? "administrator" : "operator"}.</p>
      <PasswordForm title="Change your password" submit="Change password"
        description="Enter your current password. Your other browsers and phones will be signed out."
        onConfirm={async (current) => {
          await api("POST", "/password", { current, new: next });
          setNext("");
        }}>
        <PasswordField label="New password (10+ characters)" value={next} onChange={setNext} auto="new-password" minLength={10} />
      </PasswordForm>
      <InstallApp tls={info.tls} />
      <section className="card">
        <h2>Notifications</h2>
        <p className="muted">Email and push notifications are not available yet. They arrive in a later phase.</p>
      </section>
    </main>
  );
}

function InstallApp({ tls }: { tls: boolean }) {
  const { state, install } = useInstall();
  return (
    <section className="card">
      <h2>Install the app</h2>
      {state === "installed" ? <Note kind="ok">You are using the installed app.</Note> : (
        <>
          <p>Add the panel to a phone or computer so it opens like any other app. It still works only on the home network.</p>
          {state === "available"
            ? <div><button type="button" className="primary" onClick={install}>Install on this device</button></div>
            : (
              <ul style={{ paddingLeft: 20, lineHeight: 1.6 }}>
                <li><strong>Android (Chrome):</strong> menu ⋮, then “Install app” or “Add to Home screen”.</li>
                <li><strong>iPhone or iPad (Safari):</strong> Share, then “Add to Home Screen”.</li>
                <li><strong>Computer (Chrome or Edge):</strong> the install icon at the right of the address bar.</li>
              </ul>
            )}
        </>
      )}
      {tls && (
        <Note icon="lock">
          First, each device must trust the server certificate: download <a href="/ca.crt">the certificate</a> and install it as a trusted
          certificate authority. Accepting the browser’s warning is not enough to install the app.
        </Note>
      )}
    </section>
  );
}
