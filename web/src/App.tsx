import { useEffect, useState } from "react";
import { api, handleSignOut, OFFLINE, useAction, useLoad } from "./api";
import { ErrorBoundary } from "./errorBoundary";
import { Account } from "./pages/Account";
import { Audit } from "./pages/Audit";
import { Dashboard } from "./pages/Dashboard";
import { Health } from "./pages/Health";
import { PlanViewer } from "./pages/PlanViewer";
import { Devices } from "./pages/Devices";
import { History } from "./pages/History";
import { Login } from "./pages/Login";
import { PlanEditor } from "./pages/PlanEditor";
import { Restore } from "./pages/Restore";
import { Settings } from "./pages/Settings";
import { Templates } from "./pages/Templates";
import type { SessionInfo, Status } from "./types";
import { AdminContext, Brand, Icon, Note } from "./ui";
import { confirmDiscard, leaves } from "./unsaved";

function useRoute(): string[] {
  const read = () => window.location.hash.replace(/^#\/?/, "").split("/");
  const [route, setRoute] = useState(read);
  useEffect(() => {
    let shown = window.location.hash;
    const on = () => {
      const next = window.location.hash;
      if (next === shown) return;
      if (leaves(shown, next) && !confirmDiscard()) {
        // Put the address back; replacing raises no further event.
        window.history.replaceState(null, "", shown || "#/");
        return;
      }
      shown = next;
      setRoute(read());
      window.scrollTo(0, 0);
    };
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  return route;
}

// Path, title, and whether it is for administrators only.
const pages: [string, string, boolean?][] = [
  ["", "Backup"], ["restore", "Restore"], ["plan", "Plan"], ["templates", "Templates", true], ["devices", "Trusted devices"],
  ["health", "Health"], ["history", "History"], ["audit", "Audit", true], ["settings", "Settings", true],
];

export function App() {
  const [unreachable, setUnreachable] = useState(false);
  const session = useLoad<SessionInfo>("/session", unreachable ? 5000 : 30000);
  const { reload } = session;
  useEffect(() => setUnreachable(!session.data && !!session.error), [session.data, session.error]);
  useEffect(() => handleSignOut(() => void reload()), [reload]);
  if (!session.data) return session.error ? <Unreachable error={session.error} retry={reload} /> : <div className="login">Loading…</div>;
  if (!session.data.user) return <Login info={session.data} onDone={reload} />;
  return <Panel info={session.data} onSignedOut={reload} />;
}

function Unreachable({ error, retry }: { error: string; retry: () => Promise<void> }) {
  return (
    <div className="login">
      <div>
        <Brand />
        <section className="card hero" role="status">
          <div className="badge warn"><Icon name="warn" size={30} /></div>
          <h1>{error === OFFLINE ? "Not on the home network" : "The panel is not answering"}</h1>
          <Note>{error} This screen retries by itself. Nothing is started or changed while the server is out of reach.</Note>
          <button type="button" className="primary big" onClick={() => void retry()}>Try again</button>
        </section>
      </div>
    </div>
  );
}

function Panel({ info, onSignedOut }: { info: SessionInfo; onSignedOut: () => void }) {
  const [page = "", arg] = useRoute();
  const [fast, setFast] = useState(false);
  const status = useLoad<Status>("/status", fast ? 1000 : 3000);
  const running = status.data?.run?.status === "running" || status.data?.job?.status === "running";
  useEffect(() => setFast(running), [running]);
  const admin = info.user!.role === "admin";
  const shown = pages.filter(([, , adminOnly]) => admin || !adminOnly);
  const signOut = useAction();
  // Account is not in the menu: it opens from your name at the top.
  const current = page === "account" || shown.some(([p]) => p === page) ? page : "";

  return (
    <AdminContext.Provider value={admin}>
      <header className="top">
        <div>
          <Brand />
          <nav aria-label="Main">
            {shown.map(([p, name]) => (
              <a key={p} href={`#/${p}`} aria-current={p === current ? "page" : undefined}>
                {name}
                {p === "" && !!status.data?.reminders.length && (
                  <span className="count" aria-label={`, ${status.data.reminders.length} reminder(s)`}>{status.data.reminders.length}</span>
                )}
              </a>
            ))}
          </nav>
          <div className="who">
            <span className="lan"><span className="dot" />LAN only · {window.location.hostname}</span>
            <a href="#/account" className="account" title="Your account" aria-current={current === "account" ? "page" : undefined}>
              {info.user!.username}{!admin && " · operator"}
            </a>
            <button type="button" disabled={signOut.busy}
              onClick={() => { if (confirmDiscard()) void signOut.run(async () => { await api("POST", "/logout"); onSignedOut(); }); }}>Sign out</button>
          </div>
        </div>
      </header>
      {signOut.error && (
        <main style={{ paddingBottom: 0 }}>
          <Note kind="bad" icon="warn"><strong>You are still signed in.</strong> Signing out failed: {signOut.error}</Note>
        </main>
      )}
      {(status.error || status.data?.errors.length) ? (
        <main style={{ paddingBottom: 0 }}>
          <Note kind="bad" icon="warn">{status.error ?? status.data?.errors.join(" · ")}</Note>
        </main>
      ) : null}
      <ErrorBoundary key={current} hint="Choose another page, or reload this one.">
        {current === "" && <Dashboard status={status.data} reload={status.reload} />}
        {current === "restore" && <Restore status={status.data} reload={status.reload} />}
        {current === "plan" && (admin ? <PlanEditor initial={arg} /> : <PlanViewer initial={arg} />)}
        {current === "templates" && <Templates initial={arg} />}
        {current === "devices" && <Devices status={status.data} reload={status.reload} tls={info.tls} />}
        {current === "health" && <Health />}
        {current === "history" && <History selected={arg} />}
        {current === "audit" && <Audit />}
        {current === "settings" && <Settings info={info} />}
        {current === "account" && <Account info={info} />}
      </ErrorBoundary>
    </AdminContext.Provider>
  );
}
