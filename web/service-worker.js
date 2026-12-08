const cacheName = "database-analyzer-offline-v3";
const offlinePage = "/offline.html";
const staticAssets = [offlinePage, "/ui-helpers.js", "/app.webmanifest", "/app-icon-192.png"];

self.addEventListener("install", event => {
  event.waitUntil(caches.open(cacheName).then(cache => cache.addAll(staticAssets)));
});

self.addEventListener("activate", event => {
  event.waitUntil(caches.keys().then(keys => Promise.all(keys
    .filter(key => key.startsWith("database-analyzer-offline-") && key !== cacheName)
    .map(key => caches.delete(key)))).then(() => self.clients.claim()));
});

self.addEventListener("message", event => {
  if (event.data?.type !== "cache-catalog" || !event.data.payload) return;
  event.waitUntil(caches.open(cacheName).then(cache => cache.put("/offline-catalog.json", new Response(JSON.stringify(event.data.payload), {
    headers: { "Content-Type": "application/json" },
  }))));
});

self.addEventListener("fetch", event => {
  const request = event.request;
  const url = new URL(request.url);
  if (request.method !== "GET" || url.origin !== self.location.origin) return;
  if (url.pathname === "/offline-catalog.json") {
    event.respondWith(caches.open(cacheName).then(cache => cache.match(request)).then(match => match || Response.error()));
    return;
  }
  if (request.mode === "navigate" && ["/", "/login", "/app"].includes(url.pathname)) {
    event.respondWith(fetch(request).catch(async () => {
      const cache = await caches.open(cacheName);
      return await cache.match(offlinePage) ?? Response.error();
    }));
  }
});
