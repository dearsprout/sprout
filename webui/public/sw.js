// Web Push delivers an encrypted preview in aps.alert. Only the opaque notification ID
// and target kind are kept for navigation. The page resolves the ID with its own subscription.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

self.addEventListener("push", (event) => {
  let payload = {};
  try {
    payload = event.data ? event.data.json() : {};
  } catch {
    payload = {};
  }
  const alert = (payload.aps && payload.aps.alert) || {};
  event.waitUntil(self.registration.showNotification(alert.title || "Sprout", {
    body: alert.body || "打开 Sprout 查看更新。",
    icon: "/apple-touch-icon.png",
    tag: payload.notificationId || undefined,
    data: { notificationId: payload.notificationId, targetKind: payload.targetKind },
  }));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const notificationId = event.notification.data && event.notification.data.notificationId;
  event.waitUntil((async () => {
    const pages = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    const page = pages.find((client) => new URL(client.url).origin === self.location.origin);
    if (page) {
      await page.focus();
      if (notificationId) page.postMessage({ type: "sprout.notification", notificationId });
      return;
    }
    const url = new URL("/", self.location.origin);
    if (notificationId) url.searchParams.set("notification", notificationId);
    await self.clients.openWindow(url.href);
  })());
});
