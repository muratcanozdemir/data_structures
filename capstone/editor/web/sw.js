// Keeps a copy of the page and its scripts, so that it opens with no server.
// The network comes first, so the copy is used only when it has to be.

const files = ["/", "/crdt.mjs", "/sync.mjs"];

self.addEventListener("install", event => {
  event.waitUntil(caches.open("editor").then(cache => cache.addAll(files)));
});

self.addEventListener("fetch", event => {
  const path = new URL(event.request.url).pathname;
  if (event.request.method !== "GET" || !files.includes(path)) return;
  event.respondWith((async () => {
    const cache = await caches.open("editor");
    try {
      const fresh = await fetch(event.request);
      if (fresh.ok) await cache.put(path, fresh.clone());
      return fresh;
    } catch (error) {
      const stored = await cache.match(path);
      if (stored) return stored;
      throw error;
    }
  })());
});
