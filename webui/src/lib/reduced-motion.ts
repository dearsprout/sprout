import { useSyncExternalStore } from "react";

export function useReducedMotion() {
  return useSyncExternalStore((change) => {
    const query = window.matchMedia?.("(prefers-reduced-motion: reduce)");
    query?.addEventListener("change", change);
    return () => query?.removeEventListener("change", change);
  }, () => Boolean(window.matchMedia?.("(prefers-reduced-motion: reduce)").matches), () => false);
}
