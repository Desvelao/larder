import { useEffect, useState } from "react";
import { message } from "./api";

/** How long typing has to pause before the text is checked. */
const pause = 500;

/**
 * Checks text shortly after it stops changing. A reply about older text is
 * dropped, however late it arrives, and an error goes with the next success.
 * Returns the function that ends it.
 */
export function checkLater<T>(check: () => Promise<T>, done: (result: T) => void, failed: (error: string) => void): () => void {
  let stale = false;
  const timer = setTimeout(() => {
    check().then(
      (result) => { if (!stale) { failed(""); done(result); } },
      (e) => { if (!stale) failed(message(e)); },
    );
  }, pause);
  return () => { stale = true; clearTimeout(timer); };
}

export interface Checked<T> { text: string; result: T }

/** The latest check of text, by `check`, once `enabled`. */
export function useCheck<T>(text: string, enabled: boolean, check: (text: string) => Promise<T>) {
  const [checked, setChecked] = useState<Checked<T>>();
  const [error, setError] = useState("");
  useEffect(() => {
    if (!enabled) return;
    return checkLater(() => check(text), (result) => setChecked({ text, result }), setError);
  }, [text, enabled]); // eslint-disable-line react-hooks/exhaustive-deps
  return { checked, setChecked, error };
}
