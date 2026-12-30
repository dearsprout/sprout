import { useCallback, useEffect, useRef, useState } from "react";
import { api, APIError, isConnectionFailure } from "@/client/api";
import type { Onboarding, Work } from "@/client/api";
import { errorMessage } from "@/client/format";

const settledPhases = new Set(["completed", "existing"]);
const failedStates = new Set(["failed", "cancelled"]);
const terminalStates = new Set(["completed", "failed", "cancelled"]);

export type OnboardingNotice = { kind: "model_unavailable" } | { kind: "failed"; message: string };

/** Any phase can carry a failed welcome or follow-up round, so this reads the work state, not the phase. */
export function onboardingFailedWork(state?: Onboarding) {
  return state?.workId && failedStates.has(state.workState ?? "") ? state.workId : undefined;
}

/** The language the interface is written in, as the document declares it. */
function interfaceLocale() {
  return document.documentElement.lang || "zh-CN";
}

function systemTimeZone() {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

function modelUnavailable(failure: unknown) {
  return failure instanceof APIError && failure.code === "model_unavailable";
}

/**
 * Server-owned first run of the primary chat. The welcome and the naming reply are real assistant messages on the
 * conversation stream; this hook only reads the state, starts it once on a new instance after the primary chat is
 * subscribed, and exposes the explicit start and "name later" actions. Without a model it keeps asking while the page is
 * visible, so a model configured here, in the settings or on another device starts the welcome by itself.
 */
export function useOnboarding({ primaryID, subscribed, work, paused, reportFailure }: {
  /** The shown session's ID when it is the primary chat. */
  primaryID?: string;
  /** The shown conversation's event stream is open. */
  subscribed: boolean;
  work: Work[];
  paused: boolean;
  reportFailure: () => void;
}) {
  const [state, setState] = useState<Onboarding>();
  const [notice, setNotice] = useState<OnboardingNotice>();
  const [changing, setChanging] = useState(false);
  const scope = useRef({ generation: 0, controller: new AbortController() });
  const read = useRef(0);
  const latest = useRef({ state, subscribed, primaryID, paused });
  latest.current = { state, subscribed, primaryID, paused };

  useEffect(() => {
    const controller = new AbortController();
    scope.current = { generation: scope.current.generation + 1, controller };
    setState(undefined);
    setNotice(undefined);
    setChanging(false);
    return () => controller.abort();
  }, [primaryID]);

  const sync = useCallback(async () => {
    const { generation, controller } = scope.current;
    const primary = latest.current.primaryID;
    if (!primary || controller.signal.aborted || latest.current.paused) return;
    const request = ++read.current;
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]);
    const current = () => generation === scope.current.generation && request === read.current && !signal.aborted;
    const accept = (next: Onboarding) => setState(next.sessionId === primary ? next : undefined);
    try {
      let next = await api.onboarding(signal);
      if (!current()) return;
      accept(next);
      if (next.sessionId !== primary || next.phase !== "not_started" || !latest.current.subscribed) return;
      try {
        next = await api.startOnboarding({ locale: interfaceLocale(), timezone: systemTimeZone() }, signal);
      } catch (failure) {
        // Another device changed it first: read the result instead of submitting again.
        if (!(failure instanceof APIError && failure.status === 409)) throw failure;
        next = await api.onboarding(signal);
      }
      if (!current()) return;
      accept(next);
      setNotice(undefined);
    } catch (failure) {
      if (!current()) return;
      if (modelUnavailable(failure)) {
        setNotice((known) => known?.kind === "model_unavailable" ? known : { kind: "model_unavailable" });
      } else if (failure instanceof APIError && failure.status === 404) {
        // No primary chat is bound yet: the primary-chat restore runs first and this is read again.
        setState(undefined);
      } else if (isConnectionFailure(failure)) {
        reportFailure();
      } else {
        setNotice({ kind: "failed", message: errorMessage(failure) });
      }
    }
  }, [reportFailure]);

  const change = useCallback(async (operation: (signal: AbortSignal) => Promise<Onboarding>) => {
    const { generation, controller } = scope.current;
    const primary = latest.current.primaryID;
    if (!primary || controller.signal.aborted) return;
    ++read.current;
    setChanging(true);
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]);
    try {
      const next = await operation(signal);
      if (generation !== scope.current.generation) return;
      setState(next.sessionId === primary ? next : undefined);
      setNotice(undefined);
    } catch (failure) {
      if (generation !== scope.current.generation || controller.signal.aborted) return;
      if (failure instanceof APIError && failure.status === 409) void sync();
      else if (modelUnavailable(failure)) setNotice({ kind: "model_unavailable" });
      else if (isConnectionFailure(failure)) reportFailure();
      else setNotice({ kind: "failed", message: errorMessage(failure) });
    } finally {
      if (generation === scope.current.generation) setChanging(false);
    }
  }, [reportFailure, sync]);

  // The state is not pushed. Read it when the primary chat is subscribed (first open and every reconnect) ...
  useEffect(() => {
    if (primaryID && subscribed && !paused) void sync();
  }, [primaryID, subscribed, paused, sync]);

  // ... when the page returns to the foreground ...
  useEffect(() => {
    if (!primaryID) return;
    const visible = () => { if (document.visibilityState === "visible") void sync(); };
    document.addEventListener("visibilitychange", visible);
    return () => document.removeEventListener("visibilitychange", visible);
  }, [primaryID, sync]);

  // ... every few seconds while there is no model ...
  const waitingForModel = notice?.kind === "model_unavailable";
  useEffect(() => {
    if (!waitingForModel) return;
    const timer = window.setInterval(() => { if (document.visibilityState === "visible") void sync(); }, 5000);
    return () => window.clearInterval(timer);
  }, [waitingForModel, sync]);

  // ... and after a round in the primary chat finishes while onboarding is still in progress.
  const finished = primaryID && subscribed
    ? work.filter((item) => terminalStates.has(item.state)).map((item) => item.id).sort().join(",")
    : undefined;
  const previousFinished = useRef<string>(undefined);
  useEffect(() => {
    const before = previousFinished.current;
    previousFinished.current = finished;
    if (finished === undefined || before === undefined || before === finished) return;
    const known = latest.current.state;
    if (known && (!settledPhases.has(known.phase) || (known.workId && !terminalStates.has(known.workState ?? "")))) void sync();
  }, [finished, sync]);

  const start = useCallback(() => {
    const failed = onboardingFailedWork(latest.current.state);
    if (failed) {
      void change((signal) => api.retryOnboarding(failed, signal));
      return;
    }
    void sync();
  }, [change, sync]);

  return { state, notice, changing, start };
}

export type OnboardingControl = ReturnType<typeof useOnboarding>;
