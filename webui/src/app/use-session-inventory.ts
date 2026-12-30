import { useCallback, useEffect, useRef, useState } from "react";
import { api, isConnectionFailure, streamSessionList } from "@/client/api";
import type { ServiceModelSettings, Session } from "@/client/api";
import { errorMessage } from "@/client/format";
import { hasMultiplexedStreams, notifySharedChange, refreshSharedState } from "@/client/live-transport";
import { activeTextModels } from "@/features/models/model-options";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { readPrimarySession } from "@/features/sessions/primary";
import { rememberAppIcons } from "@/features/apps/app-icon";
import { compatibleVoice } from "@/features/voice/capabilities";

type SessionSelection = { id: string; key: number; ready: boolean; explicit: boolean; sideChatDraft?: string };
export type SessionInventory = { list: Session[]; generation: number };

/** The conversations, the selected one and the models: read together, and again whenever the service reports a change. */
export function useSessionInventory({ reportFailure, isPaused, phase }: Pick<ReturnType<typeof useConnectionRecovery>, "reportFailure" | "isPaused" | "phase">) {
  const paused = Boolean(phase);
  const [inventoryRevision, setInventoryRevision] = useState(0);
  const inventoryCursor = useRef(0);
  const inventoryChanges = useRef(0);
  const [sessions, setSessions] = useState<Session[]>([]);
  useEffect(() => { rememberAppIcons(sessions.filter((session) => session.kind === "app")); }, [sessions]);
  const [{ id: selected, key: workspaceKey, ready: sessionsReady, sideChatDraft }, setSelection] =
    useState<SessionSelection>({ id: "", key: 0, ready: false, explicit: false });

  const [primary, setPrimary] = useState<{ id?: string; error?: string }>({});
  const sessionsRequest = useRef<{ controller: AbortController; refreshed: Map<string, Session>; promise: Promise<SessionInventory | undefined> }>(undefined);
  const [models, setModels] = useState<string[]>([]);
  const modelsGeneration = useRef(0);
  const [voiceAvailable, setVoiceAvailable] = useState(false);
  const [sessionsError, setSessionsError] = useState("");
  const [modelsError, setModelsError] = useState("");

  const readSessions = useCallback((parent?: AbortSignal) => {
    if (sessionsRequest.current) return sessionsRequest.current.promise;
    const controller = new AbortController();
    const refreshed = new Map<string, Session>();
    const generation = inventoryChanges.current;
    const signal = parent ? AbortSignal.any([controller.signal, parent]) : controller.signal;
    const primaryRequest = readPrimarySession(signal).catch((failure: unknown) => {
      if (signal.aborted || isConnectionFailure(failure)) throw failure;
      return { error: errorMessage(failure) };
    });
    const promise = Promise.all([api.sessions(signal), primaryRequest]).then(([list, primaryResult]) => {
      signal.throwIfAborted();
      const snapshot = { list, generation };
      if (generation !== inventoryChanges.current) return snapshot;
      // A session created or updated during the GET may not be in its response.
      const merged = [...refreshed.values(), ...list.filter((item) => !refreshed.has(item.id))];
      let primaryID: string | undefined;
      if ("error" in primaryResult) {
        setPrimary({ error: primaryResult.error });
      } else {
        primaryID = primaryResult.id;
        const index = merged.findIndex((session) => session.id === primaryID);
        if (index < 0) merged.unshift(primaryResult);
        else merged[index] = { ...merged[index], kind: primaryResult.kind, isPrimary: true, archived: false };
        setPrimary({ id: primaryID });
      }
      setSessions(merged);
      setSelection((previous) => {
        const explicit = previous.explicit && merged.some((session) => session.id === previous.id && !session.archived);
        const id = explicit ? previous.id : primaryID ?? "";
        if (previous.ready && id === previous.id && explicit === previous.explicit) return previous;
        return { ...previous, id, explicit, key: previous.key + Number(previous.ready && !previous.sideChatDraft), ready: true };
      });
      setSessionsError("");
      return snapshot;
    }).catch((failure: unknown) => {
      if (signal.aborted || isConnectionFailure(failure)) throw failure;
      setSessionsError(errorMessage(failure));
      return undefined;
    }).finally(() => {
      if (sessionsRequest.current?.controller === controller) sessionsRequest.current = undefined;
    });
    sessionsRequest.current = { controller, refreshed, promise };
    return promise;
  }, []);

  const refreshSessions = useCallback(async () => {
    if (isPaused()) return;
    try { await readSessions(AbortSignal.timeout(5000)); }
    catch { reportFailure(); }
  }, [isPaused, readSessions, reportFailure]);

  const readVoiceAvailability = useCallback((signal: AbortSignal, generation: number) => {
    void api.voiceCapabilities(signal).then((result) => {
      if (!signal.aborted && generation === modelsGeneration.current) {
        setVoiceAvailable(Boolean(result?.available && compatibleVoice(result)));
      }
    }).catch(() => { if (!signal.aborted && generation === modelsGeneration.current) setVoiceAvailable(false); });
  }, []);

  const readWorkspace = useCallback(async (signal: AbortSignal) => {
    const generation = ++modelsGeneration.current;
    readVoiceAvailability(signal, generation);
    const model = api.models(signal).then((configured) => {
      signal.throwIfAborted();
      if (generation !== modelsGeneration.current) return;
      setModels(configured);
      setModelsError("");
    }).catch((failure: unknown) => {
      if (generation !== modelsGeneration.current) return;
      if (signal.aborted || isConnectionFailure(failure)) throw failure;
      setModelsError(errorMessage(failure));
    });
    await Promise.all([readSessions(signal), model]);
  }, [readSessions, readVoiceAvailability]);

  const applyServiceModels = useCallback((snapshot: ServiceModelSettings) => {
    readVoiceAvailability(AbortSignal.timeout(15000), ++modelsGeneration.current);
    setModels(activeTextModels(snapshot));
    setModelsError("");
  }, [readVoiceAvailability]);

  const reconnect = useCallback(() => {
    if (isPaused()) return;
    void readWorkspace(AbortSignal.timeout(5000)).catch(reportFailure);
  }, [isPaused, readWorkspace, reportFailure]);

  useEffect(() => {
    const controller = new AbortController();
    if (!isPaused()) void readWorkspace(AbortSignal.any([controller.signal, AbortSignal.timeout(5000)]))
      .catch(() => { if (!controller.signal.aborted) reportFailure(); });
    return () => {
      sessionsRequest.current?.controller.abort();
      sessionsRequest.current = undefined;
      controller.abort();
    };
  }, [isPaused, readWorkspace, reportFailure]);

  useEffect(() => {
    if (paused || !sessionsReady) return;
    const synchronize = () => {
      inventoryChanges.current += 1;
      const pending = sessionsRequest.current?.promise;
      if (pending) void pending.catch(() => undefined).then(refreshSessions);
      else void refreshSessions();
      setInventoryRevision((value) => value + 1);
    };
    if (!hasMultiplexedStreams()) return refreshSharedState("sessions", synchronize);
    let timer: number | undefined;
    let fallback: (() => void) | undefined;
    const close = streamSessionList(inventoryCursor.current, (revision) => {
      inventoryCursor.current = revision;
      inventoryChanges.current += 1;
      if (timer !== undefined) return;
      timer = window.setTimeout(() => {
        timer = undefined;
        synchronize();
      }, 80);
    }, () => undefined, () => {
      close();
      fallback = refreshSharedState("sessions", synchronize);
    });
    return () => { close(); fallback?.(); window.clearTimeout(timer); };
  }, [paused, refreshSessions, sessionsReady]);

  /** Reads the list again after this page changed it. */
  function reload() {
    inventoryChanges.current += 1;
    const pending = sessionsRequest.current?.promise;
    if (pending) void pending.catch(() => undefined).then(refreshSessions);
    else void refreshSessions();
    setInventoryRevision((value) => value + 1);
    if (!hasMultiplexedStreams()) notifySharedChange("sessions");
  }

  return {
    sessions, setSessions, selected, workspaceKey, sessionsReady, sideChatDraft, setSelection, primary, sessionsError, setSessionsError,
    models, modelsError, voiceAvailable, inventoryRevision, readSessions, refreshSessions, readWorkspace, applyServiceModels, reconnect, reload,
    /** The read in progress, if any. */
    reading: () => sessionsRequest.current?.promise,
    /** A session created or updated during a read may be missing from its response. */
    keepDuringRead: (session: Session) => { sessionsRequest.current?.refreshed.set(session.id, session); },
    isCurrent: (snapshot: SessionInventory) => snapshot.generation === inventoryChanges.current,
  };
}
