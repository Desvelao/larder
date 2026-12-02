import "@fontsource/ibm-plex-mono/400.css";
import "@fontsource/ibm-plex-mono/500.css";
import "@fontsource/ibm-plex-sans/400.css";
import "@fontsource/ibm-plex-sans/500.css";
import "@fontsource/ibm-plex-sans/600.css";
import "@fontsource/ibm-plex-sans/700.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import "./install";
import "./styles.css";

createRoot(document.getElementById("root")!).render(<StrictMode><App /></StrictMode>);

// Not in development, where it would get in the way of hot reloading.
if (import.meta.env.PROD && "serviceWorker" in navigator) {
  // Fails, harmlessly, until the device trusts the server certificate.
  window.addEventListener("load", () => void navigator.serviceWorker.register("/sw.js").catch(console.warn));
}
