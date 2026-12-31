import { useSyncExternalStore } from "react";
import { api } from "@/client/api";
import type { UpdateStatus } from "@/client/types";
import { nativeUpdates, postNative } from "@/lib/native-shell";
import { availableUpdates, updating } from "./update-text";

// One status request for the rail, service card and installer. Only the service checks upstream.
const listeners = new Set<() => void>();
let snapshot: { status?: UpdateStatus; unreachable: boolean } = { unreachable: false };
// Keep the receipt when settings closes during the restart. Reloading the page clears it.
let installation: string | undefined;
export function currentInstallation() { return installation; }

let request: AbortController | undefined;
let timer: number | undefined;

function schedule() {
  window.clearTimeout(timer);
  if (listeners.size) timer = window.setTimeout(refreshStatus, snapshot.status && updating(snapshot.status) ? 1500 : 300_000);
}

export function publishStatus(status: UpdateStatus, unreachable = false, installing = false) {
  if (installing) installation = status.operationId;
  else if (status.lastResult?.id !== installation && status.operationId !== installation) installation = undefined;
  request?.abort();
  request = undefined;
  snapshot = { status, unreachable };
  listeners.forEach((notify) => notify());
  schedule();
}

export async function refreshStatus() {
  if (request || !listeners.size) return;
  const controller = request = new AbortController();
  try {
    const status = await api.updateStatus(controller.signal);
    if (!controller.signal.aborted) publishStatus(status);
  } catch {
    if (controller.signal.aborted) return;
    request = undefined;
    if (snapshot.status) publishStatus(snapshot.status, true);
    else schedule();
  }
}

function subscribe(notify: () => void) {
  listeners.add(notify);
  if (listeners.size === 1) window.addEventListener("focus", refreshStatus);
  void refreshStatus();
  return () => {
    listeners.delete(notify);
    if (listeners.size) return;
    window.removeEventListener("focus", refreshStatus);
    window.clearTimeout(timer);
    request?.abort();
    request = undefined;
    snapshot = { unreachable: false };
  };
}

const inactive = () => () => {};
const read = () => snapshot;

export function useUpdateStatus(ready: boolean) {
  return useSyncExternalStore(ready ? subscribe : inactive, read);
}

let clientVersion: string | undefined;
function subscribeClient(notify: () => void) {
  function receive(event: Event) {
    const detail = (event as CustomEvent).detail;
    if (detail?.type !== "update.status" || typeof detail.version !== "string") return;
    clientVersion = detail.version;
    notify();
  }
  window.addEventListener("sprout-native", receive);
  postNative({ type: "update.status" });
  return () => window.removeEventListener("sprout-native", receive);
}

export function useAvailableUpdate(ready: boolean, manual = false) {
  const { status, unreachable } = useUpdateStatus(ready);
  const mac = useSyncExternalStore(nativeUpdates ? subscribeClient : inactive, () => clientVersion);
  return availableUpdates(ready && !unreachable ? status : undefined, mac, manual);
}
