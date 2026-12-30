import { useSyncExternalStore } from "react";

const openViewers = new Map<string, number>();
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function registerBrowserViewer(sessionID: string, runID: string) {
  const key = `${sessionID}/${runID}`;
  openViewers.set(key, (openViewers.get(key) ?? 0) + 1);
  listeners.forEach((notify) => notify());
  return () => {
    const count = (openViewers.get(key) ?? 1) - 1;
    if (count > 0) openViewers.set(key, count);
    else openViewers.delete(key);
    listeners.forEach((notify) => notify());
  };
}

export function useBrowserViewerOpen(sessionID: string, runID: string) {
  return useSyncExternalStore(subscribe, () => openViewers.has(`${sessionID}/${runID}`));
}
