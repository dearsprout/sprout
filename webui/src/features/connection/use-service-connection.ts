import { useEffect, useRef, useState } from "react";

export type ServiceStatus = "checking" | "ready" | "unconnected" | "disconnected";

const readyKey = "sprout.service-ready.v1";
const checkInterval = 5_000;

function wasReady() {
  try {
    return window.sessionStorage.getItem(readyKey) === "1";
  } catch {
    return false;
  }
}

export function useServiceConnection() {
  const [status, setStatus] = useState<ServiceStatus>("checking");
  const [attempt, setAttempt] = useState(0);
  const previouslyReady = useRef<boolean | undefined>(undefined);

  useEffect(() => {
    previouslyReady.current ??= wasReady();
    let active = true;
    let nextCheck: number | undefined;
    let request: AbortController | undefined;
    let deadline: number | undefined;

    async function verify() {
      request = new AbortController();
      const controller = request;
      deadline = window.setTimeout(() => controller.abort(), checkInterval);
      let ready = false;
      try {
        const response = await fetch("/healthz", { signal: controller.signal, cache: "no-store" });
        if (response.ok) {
          const health: { name?: unknown; ready?: unknown } | null = await response.json();
          ready = health?.name === "sprout" && health.ready === true;
        }
      } catch {
        // The service is unavailable, unreachable, or did not return a health response.
      } finally {
        window.clearTimeout(deadline);
      }

      if (!active) return;
      if (ready) {
        if (!previouslyReady.current) {
          previouslyReady.current = true;
          try { window.sessionStorage.setItem(readyKey, "1"); } catch { /* Keep this tab's in-memory status. */ }
        }
        setStatus("ready");
      } else {
        setStatus(previouslyReady.current ? "disconnected" : "unconnected");
      }
      nextCheck = window.setTimeout(() => void verify(), checkInterval);
    }

    void verify();
    return () => {
      active = false;
      window.clearTimeout(nextCheck);
      window.clearTimeout(deadline);
      request?.abort();
    };
  }, [attempt]);

  function check() {
    setStatus("checking");
    setAttempt((current) => current + 1);
  }

  return { status, address: window.location.origin, check };
}

export type ServiceConnection = ReturnType<typeof useServiceConnection>;
