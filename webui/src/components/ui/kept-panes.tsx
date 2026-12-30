import { Activity, useDeferredValue, useState } from "react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

/**
 * Tabbed panes that stay alive once opened (R5-UI-09). The selected segment is the urgent update; the page
 * follows as a deferred (interruptible) render, so a tap never waits for a page's work and rapid switching
 * drops the pages it skipped. Pages mount on first visit and are then kept with their own scroll position,
 * expanded rows and drafts; hidden pages pause their Effects and resume reads when shown. A new `scope` (service,
 * account or session) drops every kept page so no data crosses scopes.
 */
export function useKeptPanes<T extends string>(selected: T, scope: string) {
  const shown = useDeferredValue(selected);
  const [memory, setMemory] = useState({ scope, visited: [shown] });
  let visited = memory.visited;
  if (memory.scope !== scope) {
    visited = [shown];
    setMemory({ scope, visited });
  } else if (!visited.includes(shown)) {
    visited = [...visited, shown];
    setMemory({ scope, visited });
  }
  return { shown, visited, pending: shown !== selected, scope };
}

/** Activity preserves DOM and state while cleaning up hidden-page subscriptions and timers. */
export function KeptPane({ active, label, className, children }: { active: boolean; label: string; className?: string; children: ReactNode }) {
  return <Activity mode={active ? "visible" : "hidden"}><div role="tabpanel" aria-label={label} aria-hidden={!active || undefined} inert={!active}
    className={cn("min-h-0 overflow-y-auto overscroll-contain", "flex-1", className)}>
    {children}
  </div></Activity>;
}
