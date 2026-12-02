// Service worker: keeps the app shell so the installed app opens and can say
// that the server is out of reach. The build fills in the version and file list.
//
// It never touches the API: backup data and session content are not cached, and
// nothing is queued while offline.
const CACHE = "app-shell-__VERSION__";
const FILES = __FILES__;

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches.open(CACHE)
      .then((cache) => cache.addAll(FILES.map((url) => new Request(url, { cache: "reload" }))))
      .then(() => self.skipWaiting()),
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches.keys()
      .then((names) => Promise.all(names.filter((n) => n.startsWith("app-shell-") && n !== CACHE).map((n) => caches.delete(n))))
      .then(() => self.clients.claim()),
  );
});

self.addEventListener("fetch", (event) => {
  const { request } = event;
  const url = new URL(request.url);
  if (request.method !== "GET" || url.origin !== self.location.origin) return;
  if (url.pathname.startsWith("/api/") || url.pathname === "/ca.crt") return;

  if (request.mode === "navigate") {
    // Always prefer the server; away from home, give up quickly and show the shell.
    event.respondWith(
      fetch(request, { signal: AbortSignal.timeout(4000) })
        .catch(async () => (await caches.match("/", { cacheName: CACHE })) ?? Response.error()),
    );
  } else if (FILES.includes(url.pathname)) {
    event.respondWith(caches.match(url.pathname, { cacheName: CACHE }).then((hit) => hit ?? fetch(request)));
  }
});
