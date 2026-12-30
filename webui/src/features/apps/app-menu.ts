import { useEffect, useState, useSyncExternalStore } from "react";
import { APIError, api } from "@/client/api";
import { deliverFile } from "@/lib/download-file";
import { readDynamicApp } from "./dynamic-app-api";
import { term } from "@/lib/skin-theme";

/**
 * App menu helpers: the pin shared by the chat app card and the library, the app kind, and 下载 of a static
 * page app (its page as one self-contained HTML file, pictures inline). The chat card offers 置顶 and 下载 (iOS
 * `AppMenuItems`); the library and the app itself use `app-actions.tsx`.
 */
export type AppMenuKind = "static" | "dynamic" | "other";

const pinPrefix = "sprout.library.pins.v1:";
const pinsChanged = "sprout-library-pins";

/** The library's pin key for an app; pinning from the chat card pins it in the library too. */
export function appPinKey(id: string) {
  return pinPrefix + JSON.stringify(["app", id]);
}

export function isPinned(key: string) {
  try { return localStorage.getItem(key) === "1"; } catch { return false; }
}

export function setPinned(key: string, pinned: boolean) {
  try {
    if (pinned) localStorage.setItem(key, "1");
    else localStorage.removeItem(key);
  } catch { /* Continue with this page's state. */ }
  window.dispatchEvent(new CustomEvent(pinsChanged));
}

/** Calls `listener` when a pin changes in this page (other pages report through `storage`). */
export function onPinsChanged(listener: () => void) {
  window.addEventListener(pinsChanged, listener);
  return () => window.removeEventListener(pinsChanged, listener);
}

function subscribePins(change: () => void) {
  const offLocal = onPinsChanged(change);
  window.addEventListener("storage", change);
  return () => { offLocal(); window.removeEventListener("storage", change); };
}

/** Which of these apps are pinned. */
export function usePinnedApps(ids: readonly string[]): ReadonlySet<string> {
  const pinned = useSyncExternalStore(subscribePins, () => ids.filter((id) => isPinned(appPinKey(id))).join("\n"), () => "");
  return new Set(pinned.split("\n"));
}

export function useAppPin(id: string) {
  const key = appPinKey(id);
  const pinned = useSyncExternalStore(subscribePins, () => isPinned(key), () => false);
  return { pinned, toggle: () => setPinned(key, !pinned) };
}

const kinds = new Map<string, AppMenuKind>();

/** What the app was when it was last read on this page. */
export function knownAppKind(id: string) {
  return kinds.get(id);
}

export function rememberAppKind(id: string, kind: AppMenuKind) {
  kinds.set(id, kind);
}

const resolving = new Map<string, Promise<AppMenuKind | undefined>>();

async function resolveKind(id: string): Promise<AppMenuKind | undefined> {
  const controller = new AbortController();
  try {
    await readDynamicApp(id, controller.signal);
    return "dynamic";
  } catch { /* Not a dynamic page: try the static publication. */ }
  try {
    await api.appPublication(id);
    return "static";
  } catch (failure) {
    // A missing publication is an ordinary app; other failures stay unknown and are asked again later.
    return failure instanceof APIError && failure.status === 404 ? "other" : undefined;
  }
}

export function useAppKind(id: string) {
  const [kind, setKind] = useState(() => kinds.get(id));
  useEffect(() => {
    if (kinds.has(id)) { setKind(kinds.get(id)); return; }
    let live = true;
    let pending = resolving.get(id);
    if (!pending) {
      pending = resolveKind(id).finally(() => resolving.delete(id));
      resolving.set(id, pending);
    }
    void pending.then((value) => {
      if (value) rememberAppKind(id, value);
      if (live) setKind(value);
    });
    return () => { live = false; };
  }, [id]);
  return kind;
}

function filename(title: string) {
  const cleaned = title.replace(/[/\\:?%*|"<>]/g, "").trim().slice(0, 80);
  return (cleaned || term.app) + ".html";
}

/** The published page of a static app as a file named after the app. */
async function staticAppFile(id: string) {
  const publication = await api.appPublication(id);
  const response = await fetch(`/api/v1/apps/${encodeURIComponent(id)}/publication/${encodeURIComponent(publication.version)}/resources/${encodeURIComponent(publication.entry)}`,
    { credentials: "same-origin", cache: "no-store" });
  if (!response.ok) throw new Error(`static app ${response.status}`);
  const html = await response.blob();
  return new File([html], filename(publication.title), { type: "text/html" });
}

/** 下载, or 分享 where the browser cannot keep files. Returns false when it could not be read. */
export async function downloadStaticApp(id: string) {
  try {
    const file = await staticAppFile(id);
    await deliverFile(file, file.name);
    return true;
  } catch {
    return false;
  }
}
