import { useCallback, useEffect, useRef, useState } from "react";
import type { RefObject } from "react";

export type ConnectionPhase = "reconnecting" | "disconnected";

const delays = [500, 1000, 2000];
const timeout = 5000;
/** How often a lost service is looked for after the quick attempts gave up. */
const probeInterval = 5000;

export function useConnectionRecovery(restore: RefObject<((signal: AbortSignal) => Promise<void>) | undefined>) {
  const [phase, setPhase] = useState<ConnectionPhase>();
  const current = useRef<{ phase?: ConnectionPhase; timer?: number; request?: AbortController; attempts: number }>({ attempts: 0 });
  const publish = useCallback((next?: ConnectionPhase) => {
    current.current.phase = next;
    setPhase(next);
  }, []);

  const schedule = useCallback(function schedule(immediate = false) {
    const outage = current.current;
    if (outage.request || outage.phase !== "reconnecting") return;
    window.clearTimeout(outage.timer);
    outage.timer = window.setTimeout(async () => {
      outage.timer = undefined;
      const request = new AbortController();
      const limit = window.setTimeout(() => request.abort(), timeout);
      outage.request = request;
      outage.attempts++;
      try {
        await restore.current?.(request.signal);
        if (request.signal.aborted) throw request.signal.reason;
        if (current.current === outage) publish();
      } catch {
        if (current.current !== outage) return;
        if (outage.attempts === delays.length) publish("disconnected");
      } finally {
        window.clearTimeout(limit);
        request.abort();
        outage.request = undefined;
        if (current.current === outage && outage.phase === "reconnecting") schedule();
      }
    }, immediate ? 0 : delays[outage.attempts]);
  }, [publish, restore]);

  const reportFailure = useCallback(() => {
    if (current.current.phase) return;
    current.current.attempts = 0;
    publish("reconnecting");
    schedule();
  }, [publish, schedule]);

  const retry = useCallback(() => {
    if (current.current.phase === "disconnected") {
      current.current.attempts = 0;
      publish("reconnecting");
    }
    schedule(true);
  }, [publish, schedule]);

  // Reconnects by itself once the service answers again; until then the state stays 已断开连接.
  useEffect(() => {
    if (phase !== "disconnected") return;
    const probe = async () => {
      if (document.visibilityState === "hidden") return;
      try {
        const response = await fetch("/healthz", { cache: "no-store", signal: AbortSignal.timeout(probeInterval) });
        if (response.ok) retry();
      } catch { /* Still away. */ }
    };
    const timer = window.setInterval(() => void probe(), probeInterval);
    const now = () => void probe();
    window.addEventListener("online", now);
    document.addEventListener("visibilitychange", now);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("online", now);
      document.removeEventListener("visibilitychange", now);
    };
  }, [phase, retry]);

  const isPaused = useCallback(() => current.current.phase !== undefined, []);

  useEffect(() => {
    function online() { if (current.current.phase === "reconnecting") retry(); }
    window.addEventListener("offline", reportFailure);
    window.addEventListener("online", online);
    if (!navigator.onLine) reportFailure();
    return () => {
      window.removeEventListener("offline", reportFailure);
      window.removeEventListener("online", online);
      window.clearTimeout(current.current.timer);
      current.current.request?.abort();
      current.current = { attempts: 0 };
    };
  }, [reportFailure, retry]);

  return { phase, reportFailure, retry, isPaused };
}
