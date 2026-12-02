import { useCallback, useEffect, useRef, useState } from "react";
import type { Issue } from "./types";

export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string, public issues: Issue[] = []) {
    super(message);
  }
}

export const OFFLINE = "Cannot reach the server. Check that you are on the home network.";

let onSignedOut = () => {};
export function handleSignOut(fn: () => void) { onSignedOut = fn; }

export async function api<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch("/api" + path, {
      method,
      // The custom header proves the request comes from this page (CSRF).
      headers: { "X-Backup-Panel": "1", ...(method === "GET" ? {} : { "Content-Type": "application/json" }) },
      body: method === "GET" ? undefined : JSON.stringify(body ?? {}),
      // Reads give up rather than hang when the server is out of reach.
      signal: method === "GET" ? AbortSignal.timeout(10_000) : undefined,
    });
  } catch {
    throw new ApiError(0, "offline", OFFLINE);
  }
  const data = await res.json().catch(() => null);
  if (!res.ok) {
    if (res.status === 401 && data?.code === "unauthorized") onSignedOut();
    throw new ApiError(res.status, data?.code ?? "error", data?.error ?? `Request failed (${res.status})`, data?.issues);
  }
  return data as T;
}

export const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

/** Whether a failed request may succeed if simply sent again. */
const transient = (e: unknown) => !(e instanceof ApiError) || e.status === 0 || e.status === 408 || e.status === 429 || e.status >= 500;

/** First wait before loading again after a failure; it doubles up to retryMax. */
export const retryFirst = 2_000;
const retryMax = 30_000;

/**
 * Loads path, again every `every` ms if given. Pass null to load nothing.
 * Without `every`, a load that fails for a passing reason (offline, server
 * error) is tried again, waiting longer each time.
 */
export function useLoad<T>(path: string | null, every?: number) {
  const [state, setState] = useState<{ path: string | null; data?: T; error?: string }>({ path });
  const current = useRef(path);
  current.current = path;
  /** Resolves to false if loading failed and is worth trying again. */
  const load = useCallback(async () => {
    if (path === null) return true;
    try {
      const data = await api<T>("GET", path);
      if (current.current === path) setState({ path, data });
      return true;
    } catch (e) {
      if (current.current === path) setState((s) => ({ path, data: s.path === path ? s.data : undefined, error: message(e) }));
      return !transient(e);
    }
  }, [path]);
  const reload = useCallback(async () => { await load(); }, [load]);
  useEffect(() => {
    let timer: number | undefined;
    let stopped = false;
    let wait = retryFirst;
    const tick = async () => {
      const done = await load();
      if (stopped) return;
      if (every) {
        timer = window.setTimeout(tick, every);
      } else if (!done) {
        timer = window.setTimeout(tick, wait);
        wait = Math.min(wait * 2, retryMax);
      }
    };
    void tick();
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [load, every]);
  const fresh = state.path === path;
  return { data: fresh ? state.data : undefined, error: fresh ? state.error : undefined, reload };
}

/** Runs an action, exposing whether it is in progress and its error. */
export function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const run = useCallback(async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await fn();
      return true;
    } catch (e) {
      setError(message(e));
      return false;
    } finally {
      setBusy(false);
    }
  }, []);
  return { busy, error, run };
}
