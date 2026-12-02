import { useSyncExternalStore } from "react";

// The browser offers installation once, possibly before Account is open, so
// the offer is captured as soon as the app loads.
interface InstallPrompt extends Event { prompt: () => Promise<unknown> }

let offer: InstallPrompt | null = null;
let installed = false;
const listeners = new Set<() => void>();
const changed = () => listeners.forEach((l) => l());

window.addEventListener("beforeinstallprompt", (e) => {
  e.preventDefault();
  offer = e as InstallPrompt;
  changed();
});
window.addEventListener("appinstalled", () => {
  offer = null;
  installed = true;
  changed();
});

const standalone = () =>
  window.matchMedia("(display-mode: standalone)").matches || (navigator as { standalone?: boolean }).standalone === true;

export type InstallState = "installed" | "available" | "manual";

export function useInstall(): { state: InstallState; install: () => void } {
  const state = useSyncExternalStore(
    (listener) => { listeners.add(listener); return () => listeners.delete(listener); },
    (): InstallState => (installed || standalone() ? "installed" : offer ? "available" : "manual"),
  );
  return {
    state,
    install: () => {
      const current = offer;
      offer = null; // an offer can be used only once
      void current?.prompt().finally(changed);
    },
  };
}
