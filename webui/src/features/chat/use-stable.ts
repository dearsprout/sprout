import { useCallback, useRef } from "react";

/** One function for the component's life that always runs the newest version of `run`. */
export function useStable<Args extends unknown[], Result>(run: (...args: Args) => Result) {
  const newest = useRef(run);
  newest.current = run;
  return useCallback((...args: Args) => newest.current(...args), []);
}
