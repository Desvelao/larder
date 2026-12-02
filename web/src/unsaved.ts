/** Keeps unsaved edits from being lost by leaving the editor that holds them. */
import { useEffect } from "react";

const editors = new Set<object>();

const warn = (e: BeforeUnloadEvent) => {
  e.preventDefault();
  e.returnValue = ""; // older browsers ask only if this is set
};

/** Marks that there are edits to lose, until the returned function is called. */
export function holdUnsaved(): () => void {
  const editor = {};
  editors.add(editor);
  // Closing or reloading the tab: the browser asks in its own words.
  if (editors.size === 1) window.addEventListener("beforeunload", warn);
  return () => {
    editors.delete(editor);
    if (!editors.size) window.removeEventListener("beforeunload", warn);
  };
}

/** Guards the calling editor while `dirty`. */
export function useUnsaved(dirty: boolean) {
  useEffect(() => (dirty ? holdUnsaved() : undefined), [dirty]);
}

/** Asks before edits are thrown away. True if there are none, or that is fine. */
export function confirmDiscard(): boolean {
  return !editors.size || window.confirm("Discard your unsaved changes?");
}

/** Whether going from one #/page/item address to another closes what is open. */
export function leaves(from: string, to: string): boolean {
  const parts = (hash: string) => hash.replace(/^#\/?/, "").split("/");
  const [page, item = ""] = parts(from);
  const [nextPage, nextItem = ""] = parts(to);
  return page !== nextPage || (nextItem !== "" && nextItem !== item);
}
