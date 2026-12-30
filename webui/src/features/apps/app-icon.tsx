import { useEffect, useState, useSyncExternalStore } from "react";
import type { ReactNode } from "react";
import { api, APIError } from "@/client/api";
import type { AppIconRef } from "@/client/api";
import { cn } from "@/lib/utils";

// The current icon of each app, as the latest session list, message reference or `app.updated` event gave it.
// `null` means the app has no icon; an app never seen shows the fallback.
const icons = new Map<string, AppIconRef | null>();
const listeners = new Set<() => void>();
const images = new Map<string, Promise<string>>();
/** Finished `images`, so an icon that is shown again needs no fallback first. */
const sources = new Map<string, string>();

export function rememberAppIcons(entries: Iterable<{ id: string; icon?: AppIconRef | null }>) {
  let changed = false;
  for (const { id, icon } of entries) {
    if (icon === undefined) continue;
    const previous = icons.get(id);
    if (icons.has(id) && previous?.etag === icon?.etag && previous?.url === icon?.url) continue;
    icons.set(id, icon);
    changed = true;
  }
  if (changed) listeners.forEach((listener) => listener());
}

/**
 * Asks for the app's icon again after a `app.updated` event: the plan may have chosen a new one. The response
 * ETag says whether it changed; a missing icon becomes null.
 */
export async function refreshAppIcon(appID: string) {
  const url = `/api/v1/apps/${encodeURIComponent(appID)}/_icon`;
  try {
    const { blob, etag } = await api.appIcon(url);
    if (!etag || icons.get(appID)?.etag === etag) return;
    const key = `${url}#${etag}`;
    const source = URL.createObjectURL(blob);
    sources.set(key, source);
    images.set(key, Promise.resolve(source));
    rememberAppIcons([{ id: appID, icon: { url, etag } }]);
  } catch (error) {
    if (error instanceof APIError && error.status === 404) rememberAppIcons([{ id: appID, icon: null }]);
  }
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

/** One request per icon version; the object URL stays for the page's lifetime (icons are small and few). */
function image(icon: AppIconRef) {
  const key = `${icon.url}#${icon.etag}`;
  let loading = images.get(key);
  if (!loading) {
    loading = api.appIcon(icon.url).then(({ blob }) => {
      const source = URL.createObjectURL(blob);
      sources.set(key, source);
      return source;
    });
    loading.catch(() => images.delete(key));
    images.set(key, loading);
  }
  return loading;
}

/** The app's 3D icon, or `fallback` while it loads, when it fails and when the app has none. */
export function AppIcon({ appID, className, fallback }: { appID: string; className?: string; fallback: ReactNode }) {
  const icon = useSyncExternalStore(subscribe, () => icons.get(appID));
  const [shown, setShown] = useState<{ etag: string; src: string } | undefined>(() => {
    const src = icon && sources.get(`${icon.url}#${icon.etag}`);
    return src ? { etag: icon.etag, src } : undefined;
  });
  useEffect(() => {
    if (!icon) return;
    let live = true;
    image(icon).then((src) => { if (live) setShown({ etag: icon.etag, src }); }, () => {});
    return () => { live = false; };
  }, [icon]);
  if (!icon || shown?.etag !== icon.etag) return fallback;
  return <img src={shown.src} alt="" aria-hidden="true" draggable={false} onError={() => setShown(undefined)}
    className={cn("shrink-0 object-contain", className)} />;
}
