import { api } from "@/client/api";

/**
 * Web notifications (docs/tech/api/http-sse.md). The browser keeps a random subscription ID; the
 * service worker (`public/sw.js`) shows the generic lock-screen text and, on a click, hands the opaque notification
 * ID to an open Sprout page (or opens one with `?notification=`), which resolves it with that subscription ID.
 */
const idKey = "sprout.webPush.subscriptionId";
export const notificationParam = "notification";

export type WebPushSupport = "supported" | "insecure" | "unsupported";

export function webPushSupport(): WebPushSupport {
  if (typeof window === "undefined") return "unsupported";
  if (!window.isSecureContext) return "insecure";
  return "serviceWorker" in navigator && "PushManager" in window && "Notification" in window ? "supported" : "unsupported";
}

function readID() {
  try {
    return window.localStorage.getItem(idKey) ?? undefined;
  } catch {
    return undefined;
  }
}

/** The stored subscription ID, or a new one (saved only once a subscription is sent). */
export function subscriptionID(create = false) {
  const stored = readID();
  if (stored || !create) return stored;
  return crypto.randomUUID();
}

function saveID(id: string | undefined) {
  try {
    if (id) window.localStorage.setItem(idKey, id);
    else window.localStorage.removeItem(idKey);
  } catch {
    /* Without storage the subscription lasts for this page only. */
  }
}

function applicationServerKey(base64url: string) {
  const base64 = base64url.replace(/-/g, "+").replace(/_/g, "/").padEnd(Math.ceil(base64url.length / 4) * 4, "=");
  return Uint8Array.from(atob(base64), (character) => character.charCodeAt(0));
}

function sameKey(subscription: PushSubscription, key: Uint8Array) {
  const current = subscription.options?.applicationServerKey;
  if (!current) return true;
  const bytes = new Uint8Array(current);
  return bytes.length === key.length && bytes.every((value, index) => value === key[index]);
}

async function registration() {
  await navigator.serviceWorker.register("/sw.js", { scope: "/" });
  return navigator.serviceWorker.ready;
}

export class NotificationPermissionDenied extends Error {}

/** Asks for permission, subscribes this browser and registers it with the service. */
export async function enableWebPush(vapidPublicKey: string) {
  const permission = Notification.permission === "granted" ? "granted" : await Notification.requestPermission();
  if (permission !== "granted") throw new NotificationPermissionDenied("通知权限未开启");
  const key = applicationServerKey(vapidPublicKey);
  const worker = await registration();
  let subscription = await worker.pushManager.getSubscription();
  if (subscription && !sameKey(subscription, key)) {
    await subscription.unsubscribe();
    subscription = null;
  }
  subscription ??= await worker.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  const { endpoint, keys } = subscription.toJSON();
  if (!endpoint || !keys?.p256dh || !keys.auth) throw new Error("浏览器未返回完整的通知订阅");
  const id = subscriptionID(true)!;
  await api.saveWebNotificationSubscription(id, { endpoint, keys: { p256dh: keys.p256dh, auth: keys.auth } }, true);
  saveID(id);
}

/** Removes the service's subscription and this browser's push subscription. */
export async function disableWebPush() {
  const id = subscriptionID();
  if (id) await api.deleteWebNotificationSubscription(id);
  saveID(undefined);
  const worker = await navigator.serviceWorker.getRegistration("/");
  await (await worker?.pushManager.getSubscription())?.unsubscribe();
}

export type NotificationTarget = { kind: "session"; sessionId: string; messageId: string } | { kind: "feed" };

/** Resolves a clicked notification into where to go; undefined when it no longer has a target. */
export async function resolveNotification(notificationID: string): Promise<NotificationTarget | undefined> {
  const id = subscriptionID();
  if (!id) return undefined;
  try {
    const target = await api.webNotificationTarget(id, notificationID);
    if (target.targetKind === "feed") return { kind: "feed" };
    return target.sessionId ? { kind: "session", sessionId: target.sessionId, messageId: target.messageId } : undefined;
  } catch {
    return undefined;
  }
}

/** Calls `open` for notification clicks: a message from the service worker, or `?notification=` on first load. */
export function listenForNotificationClicks(open: (notificationID: string) => void) {
  const url = new URL(window.location.href);
  const initial = url.searchParams.get(notificationParam);
  if (initial) {
    url.searchParams.delete(notificationParam);
    window.history.replaceState(window.history.state, "", url);
    open(initial);
  }
  if (!("serviceWorker" in navigator)) return () => undefined;
  const receive = (event: MessageEvent) => {
    const data = event.data as { type?: string; notificationId?: string } | null;
    if (data?.type === "sprout.notification" && typeof data.notificationId === "string") open(data.notificationId);
  };
  navigator.serviceWorker.addEventListener("message", receive);
  return () => navigator.serviceWorker.removeEventListener("message", receive);
}
