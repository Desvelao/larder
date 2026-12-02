import { describe, expect, it, vi } from "vitest";
import template from "../sw.js?raw";

type Handler = (event: Record<string, unknown>) => void;

/** Runs a service worker's code against stand-ins for its globals. */
function start(source: string, stored: string[] = [], fetched = vi.fn(async () => new Response("network"))) {
  const handlers: Record<string, Handler> = {};
  const cache = { addAll: vi.fn(async (_: Request[]) => {}) };
  const caches = {
    open: vi.fn(async (_: string) => cache), keys: vi.fn(async () => stored), delete: vi.fn(async (_: string) => true),
    match: vi.fn(async (key: string) => new Response(`cached ${key}`)),
  };
  const self = {
    addEventListener: (name: string, fn: Handler) => { handlers[name] = fn; },
    skipWaiting: vi.fn(), clients: { claim: vi.fn() }, location: { origin: "https://panel" },
  };
  class FakeRequest { constructor(public url: string, public init: unknown) {} }
  new Function("self", "caches", "fetch", "Request", source)(self, caches, fetched, FakeRequest);
  const wait = async (name: string) => {
    let done: Promise<unknown> | undefined;
    handlers[name]({ waitUntil: (p: Promise<unknown>) => { done = p; } });
    await done;
  };
  /** The worker's answer to a request, or undefined if it leaves it alone. */
  const request = (url: string, method = "GET", mode = "no-cors") => {
    let answer: Promise<Response> | undefined;
    handlers.fetch({ request: { url, method, mode }, respondWith: (p: Promise<Response>) => { answer = p; } });
    return answer;
  };
  return { cache, caches, self, wait, request, fetched };
}

const source = template.replace("__VERSION__", "v2").replace("__FILES__", '["/","/app.js"]');

describe("service worker", () => {
  it("stores the shell and removes only older shells", async () => {
    const w = start(source, ["app-shell-v1", "app-shell-v2", "other"]);
    await w.wait("install");
    expect(w.caches.open).toHaveBeenCalledWith("app-shell-v2");
    expect(w.cache.addAll.mock.calls[0][0].map((r) => r.url)).toEqual(["/", "/app.js"]);
    await w.wait("activate");
    expect(w.caches.delete.mock.calls).toEqual([["app-shell-v1"]]);
  });

  it("never handles the API, the certificate, changes or other sites", () => {
    const w = start(source);
    for (const [url, method] of [
      ["https://panel/api/status", "GET"], ["https://panel/api/runs", "POST"], ["https://panel/ca.crt", "GET"],
      ["https://panel/app.js", "POST"], ["https://elsewhere/app.js", "GET"], ["https://panel/unknown", "GET"],
    ]) {
      expect(w.request(url, method), url).toBeUndefined();
    }
    expect(w.request("https://panel/api/status", "GET", "navigate")).toBeUndefined();
  });

  it("serves listed files from the cache", async () => {
    expect(await (await start(source).request("https://panel/app.js"))!.text()).toBe("cached /app.js");
  });

  it("prefers the server for pages, and shows the shell without it", async () => {
    const online = start(source);
    expect(await (await online.request("https://panel/", "GET", "navigate"))!.text()).toBe("network");
    const offline = start(source, [], vi.fn(async () => { throw new TypeError("offline"); }));
    expect(await (await offline.request("https://panel/", "GET", "navigate"))!.text()).toBe("cached /");
  });

  it("is built with its version and files filled in", async () => {
    // Loaded this way so that the type check leaves the build configuration out.
    const path = "../vite.config";
    const config = (await import(/* @vite-ignore */ path)).default;
    const plugin = config.plugins.flat().find((p: { name?: string }) => p?.name === "service-worker");
    const emitted: { fileName: string; source: string }[] = [];
    plugin.generateBundle.call({ emitFile: (f: { fileName: string; source: string }) => emitted.push(f) }, {},
      { "assets/app.js": {}, "assets/app.css": {}, "assets/font-latin-400-normal-x.woff2": {}, "assets/font-greek-400-normal-x.woff2": {}, "index.html": {} });
    expect(emitted).toHaveLength(1);
    expect(emitted[0].fileName).toBe("sw.js");
    expect(emitted[0].source).not.toMatch(/__VERSION__|__FILES__/);
    const files: string[] = JSON.parse(emitted[0].source.match(/const FILES = (.*);/)![1]);
    expect(files).toEqual(expect.arrayContaining(["/", "/assets/app.js", "/assets/app.css", "/assets/font-latin-400-normal-x.woff2", "/manifest.webmanifest"]));
    expect(files.some((f) => /greek|index\.html|^\/api/.test(f))).toBe(false);
  });
});
