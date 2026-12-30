import { useEffect, useState } from "react";
import { api, streamAssistantStatus } from "@/client/api";
import type { AssistantStatus } from "@/client/api";
import { hasMultiplexedStreams } from "@/client/live-transport";

const retryInterval = 4_000;

export function useAssistantStatus(sessionID?: string, paused = false) {
  const [snapshot, setSnapshot] = useState<AssistantStatus>();

  useEffect(() => {
    setSnapshot(undefined);
    if (!sessionID || paused) return;
    const id = sessionID;
    const multiplexed = hasMultiplexedStreams();
    const controller = new AbortController();
    let latest: AssistantStatus | undefined;
    let streaming = false;
    let fetching = false;
    let expiryTimer: number | undefined;
    let reconnectTimer: number | undefined;
    let close: (() => void) | undefined;
    let eventCount = 0;

    function publish() {
      if (controller.signal.aborted) return;
      window.clearTimeout(expiryTimer);
      const remaining = latest ? Date.parse(latest.expiresAt) - Date.now() : 0;
      setSnapshot(remaining > 0 ? latest : undefined);
      if (remaining > 0) {
        expiryTimer = window.setTimeout(() => {
          publish();
          void refresh();
        }, remaining);
      }
    }

    function receive(next: AssistantStatus, newerEventArrived = false) {
      if (controller.signal.aborted || next?.sessionId !== id || !next.revision || typeof next.label !== "string"
          || !["online", "responding", "working", "awaiting_approval"].includes(next.status)) return;
      const observed = Date.parse(next.observedAt);
      const previous = latest ? Date.parse(latest.observedAt) : -Infinity;
      if (!Number.isFinite(observed) || !Number.isFinite(Date.parse(next.expiresAt))
          || observed < previous || (observed === previous && newerEventArrived)) return;
      latest = next;
      publish();
    }

    async function refresh() {
      if (fetching || controller.signal.aborted) return;
      fetching = true;
      const before = eventCount;
      try {
        receive(await api.assistantStatus(id, controller.signal), eventCount !== before);
      } catch {
        // Keep a previously observed snapshot only until its server deadline.
      } finally {
        fetching = false;
      }
    }

    function subscribe() {
      if (controller.signal.aborted || typeof EventSource === "undefined") return;
      close = streamAssistantStatus(id, (next, revision) => {
        if (!next || next.revision !== revision || next.sessionId !== id) return;
        streaming = true;
        eventCount++;
        receive(next);
      }, (closed) => {
        streaming = false;
        void refresh();
        if (closed) reconnectTimer = window.setTimeout(subscribe, retryInterval);
      });
    }

    function recoverWhenVisible() {
      if (document.visibilityState !== "visible") return;
      publish();
      void refresh();
    }

    if (multiplexed) subscribe();
    void refresh();
    const fallback = window.setInterval(() => {
      if (document.visibilityState === "visible" && (!streaming || !latest || Date.parse(latest.expiresAt) <= Date.now())) {
        void refresh();
      }
    }, multiplexed ? retryInterval : 2000);
    window.addEventListener("online", recoverWhenVisible);
    document.addEventListener("visibilitychange", recoverWhenVisible);
    return () => {
      controller.abort();
      close?.();
      window.clearInterval(fallback);
      window.clearTimeout(expiryTimer);
      window.clearTimeout(reconnectTimer);
      window.removeEventListener("online", recoverWhenVisible);
      document.removeEventListener("visibilitychange", recoverWhenVisible);
    };
  }, [sessionID, paused]);

  return snapshot && snapshot.sessionId === sessionID && Date.parse(snapshot.expiresAt) > Date.now() ? snapshot : undefined;
}
