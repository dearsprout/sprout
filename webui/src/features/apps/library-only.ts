import { useSyncExternalStore } from "react";

/**
 * Apps moved into the library (移入资源) in this browser: the sidebar and the tab bar no longer list them; the
 * library still does. Kept per browser origin like the tab layout (`use-tab-layout.ts`), which is how the Web
 * client tells services apart. Same rule as iOS `LibraryOnlyApps`.
 */
export const libraryOnlyKey = "sprout.libraryOnlyApps.v1";
const changedEvent = "sprout-library-only-apps";
const empty: ReadonlySet<string> = new Set();
let cached: { raw: string | null; ids: ReadonlySet<string> } = { raw: null, ids: empty };

function read(): ReadonlySet<string> {
  let raw: string | null = null;
  try { raw = localStorage.getItem(libraryOnlyKey); } catch { /* Nothing stored. */ }
  if (raw === cached.raw) return cached.ids;
  let ids = empty;
  try {
    const value: unknown = raw ? JSON.parse(raw) : [];
    if (Array.isArray(value)) ids = new Set(value.filter((id): id is string => typeof id === "string" && id.length > 0 && id.length <= 200));
  } catch { /* A damaged list counts as empty. */ }
  cached = { raw, ids };
  return ids;
}

export function libraryOnlyApps() {
  return read();
}

export function setLibraryOnly(id: string, libraryOnly: boolean) {
  const ids = new Set(read());
  if (libraryOnly) ids.add(id);
  else ids.delete(id);
  try { localStorage.setItem(libraryOnlyKey, JSON.stringify([...ids].sort())); }
  catch { cached = { raw: cached.raw, ids }; /* Kept for this page only. */ }
  window.dispatchEvent(new CustomEvent(changedEvent));
}

function subscribe(change: () => void) {
  const storage = (event: StorageEvent) => { if (event.key === libraryOnlyKey) change(); };
  window.addEventListener(changedEvent, change);
  window.addEventListener("storage", storage);
  return () => {
    window.removeEventListener(changedEvent, change);
    window.removeEventListener("storage", storage);
  };
}

export function useLibraryOnlyApps(): ReadonlySet<string> {
  return useSyncExternalStore(subscribe, read, () => empty);
}
