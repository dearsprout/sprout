type SharedChange = "identity" | "sessions" | "permissions" | "skins";

export function hasMultiplexedStreams() {
  const navigation = performance.getEntriesByType("navigation")[0] as PerformanceNavigationTiming | undefined;
  return typeof EventSource !== "undefined" && /^(h2|h3(?:-\d+)?)$/.test(navigation?.nextHopProtocol ?? "");
}

let changes: BroadcastChannel | undefined;

function changeChannel() {
  if (!changes && typeof BroadcastChannel !== "undefined") {
    try { changes = new BroadcastChannel("sprout.invalidations.v1"); }
    catch { /* Periodic reads also support browsers without a channel. */ }
  }
  return changes;
}

export function notifySharedChange(change: SharedChange) {
  changeChannel()?.postMessage(change);
}

export function refreshSharedState(change: SharedChange, refresh: () => void, { poll = true }: { poll?: boolean } = {}) {
  const channel = changeChannel();
  const receive = (event: MessageEvent) => { if (event.data === change) refresh(); };
  const whenVisible = () => { if (document.visibilityState === "visible") refresh(); };
  channel?.addEventListener("message", receive);
  window.addEventListener("online", whenVisible);
  document.addEventListener("visibilitychange", whenVisible);
  const timer = poll ? window.setInterval(whenVisible, 5000) : undefined;
  return () => {
    channel?.removeEventListener("message", receive);
    window.removeEventListener("online", whenVisible);
    document.removeEventListener("visibilitychange", whenVisible);
    if (timer !== undefined) window.clearInterval(timer);
  };
}
