import { useCallback, useEffect, useState } from "react";
import type { Session } from "@/client/api";
import { useLibraryOnlyApps } from "@/features/apps/library-only";
import { parseTabLayout, placeTabSlot, pruneTabLayout, replaceTabSlot, sameLayout, slotApp, tabLayoutKey } from "./tab-layout";
import type { TabSlot } from "./tab-layout";

function read() {
  try { return parseTabLayout(localStorage.getItem(tabLayoutKey)); }
  catch { return parseTabLayout(null); }
}

function save(slots: readonly TabSlot[]) {
  try { localStorage.setItem(tabLayoutKey, JSON.stringify(slots)); }
  catch { /* The layout still applies to this page. */ }
}

/**
 * The tab bar's five slots, kept per browser origin. The Web client has no account-identity API;
 * deployments that change the authenticated account behind one origin need that contract before
 * these preferences can be account-scoped. Never derive an account from the assistant identity.
 * Apps that disappear from a ready inventory, or move into the library (移入资源), give their slot back to a
 * displaced page.
 */
export function useTabLayout(sessions: readonly Session[], inventoryReady: boolean) {
  const [slots, setSlots] = useState<TabSlot[]>(read);

  const update = useCallback((next: TabSlot[]) => {
    setSlots((previous) => {
      if (sameLayout(previous, next)) return previous;
      save(next);
      return next;
    });
  }, []);

  const libraryOnly = useLibraryOnlyApps();
  const appIDs = sessions.filter((session) => session.kind === "app" && !session.archived && !libraryOnly.has(session.id))
    .map((session) => session.id).join("\n");
  useEffect(() => {
    if (!inventoryReady) return;
    const existing = new Set(appIDs ? appIDs.split("\n") : []);
    setSlots((previous) => {
      if (!previous.some((slot) => slotApp(slot) !== undefined)) return previous;
      const next = pruneTabLayout(previous, existing);
      if (sameLayout(previous, next)) return previous;
      save(next);
      return next;
    });
  }, [inventoryReady, appIDs]);

  // Another tab of the same instance can rearrange the bar.
  useEffect(() => {
    const sync = (event: StorageEvent) => { if (event.key === tabLayoutKey) setSlots(read()); };
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, []);

  const place = useCallback((item: TabSlot, target: TabSlot) => {
    setSlots((previous) => {
      const next = placeTabSlot(previous, item, target);
      if (sameLayout(previous, next)) return previous;
      save(next);
      return next;
    });
  }, []);

  const replace = useCallback((target: TabSlot, item: TabSlot) => {
    setSlots((previous) => {
      const next = replaceTabSlot(previous, target, item);
      if (sameLayout(previous, next)) return previous;
      save(next);
      return next;
    });
  }, []);

  return { slots, place, replace, update };
}
