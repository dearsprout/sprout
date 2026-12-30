import { useCallback, useEffect, useRef, useState } from "react";
import { api, observeConversationEvents, streamConversationEvents } from "@/client/api";
import type { Artifact, SproutEvent } from "@/client/api";
import { errorMessage } from "@/client/format";

type Snapshot = { sessionID: string; artifacts: Artifact[]; error: string };

// The list read last on this page: the library shows it at once when it opens again, then updates it.
let latest: Snapshot | undefined;

export function useArtifacts(sessionID?: string, reuseConversation = false) {
  const [snapshot, setSnapshot] = useState<Snapshot | undefined>(() => latest?.sessionID === sessionID ? latest : undefined);
  const [reading, setReading] = useState(false);
  const request = useRef<AbortController>(undefined);

  const load = useCallback(async () => {
    if (!sessionID) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setReading(true);
    try {
      const artifacts = await api.artifacts(sessionID, controller.signal);
      if (controller.signal.aborted) return;
      latest = { sessionID, artifacts, error: "" };
      setSnapshot(latest);
    } catch (failure) {
      if (!controller.signal.aborted) {
        setSnapshot((previous) => ({ sessionID, artifacts: previous?.sessionID === sessionID ? previous.artifacts : [],
          error: errorMessage(failure) }));
      }
    } finally {
      if (request.current === controller) {
        request.current = undefined;
        setReading(false);
      }
    }
  }, [sessionID]);

  useEffect(() => {
    if (!sessionID) return;
    let disconnect: (() => void) | undefined;
    let timer: number | undefined;

    function refreshSoon() {
      if (timer !== undefined) return;
      timer = window.setTimeout(() => { timer = undefined; void load(); }, 80);
    }

    if (typeof EventSource !== "undefined") {
      const onEvent = (event: SproutEvent) => { if (event.type === "artifact.updated") refreshSoon(); };
      const onConnection = (connected: boolean) => { if (connected) refreshSoon(); };
      disconnect = reuseConversation ? observeConversationEvents(sessionID, onEvent, onConnection)
        : streamConversationEvents(sessionID, 0, onEvent, onConnection);
    }
    window.addEventListener("online", refreshSoon);
    void load();
    return () => {
      disconnect?.();
      request.current?.abort();
      request.current = undefined;
      window.removeEventListener("online", refreshSoon);
      window.clearTimeout(timer);
    };
  }, [sessionID, reuseConversation, load]);

  const current = snapshot?.sessionID === sessionID ? snapshot : undefined;
  return { ...current, loading: Boolean(sessionID && !current), reading, reload: () => { void load(); },
    retry: () => { if (!request.current) void load(); } };
}
