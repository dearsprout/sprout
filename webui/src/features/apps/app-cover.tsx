import { useEffect, useState } from "react";
import { api, isConnectionFailure, observeAppPreview } from "@/client/api";
import { useBrowserDark } from "@/lib/browser-theme";
import { useAppAccent } from "@/features/apps/app-accent";
import { isPhone } from "@/lib/phone";

/** Covers already read on this page, so a card that is shown again has its picture at once. */
const appCovers = new Map<string, { url: string; etag?: string }>();

function keepAppCover(key: string, cover?: { url: string; etag?: string }) {
  const previous = appCovers.get(key);
  // A picture on screen keeps showing after its address is released.
  if (previous) URL.revokeObjectURL(previous.url);
  appCovers.delete(key);
  if (cover) appCovers.set(key, cover);
  const oldest = appCovers.keys().next().value;
  if (appCovers.size > 40 && oldest !== undefined) keepAppCover(oldest);
}

/**
 * The address of the app's page picture, or undefined while there is none. Chat cards and the library share the
 * pictures. With a chat session it also follows that chat's `app.updated` events.
 */
export function useAppCover(appID: string, sessionID?: string) {
  const dark = useBrowserDark();
  const accent = useAppAccent();
  // On a phone the picture shows the phone page, as on iOS; the desktop page would be too small to read.
  const phone = isPhone();
  const coverKey = `${appID}:${dark ? "dark" : "light"}:${accent}:${phone ? "phone" : "desktop"}`;
  const [cover, setCover] = useState<{ url: string } | undefined>(() => appCovers.get(coverKey));
  useEffect(() => {
    let controller: AbortController;
    const load = () => {
      controller?.abort();
      const request = new AbortController();
      controller = request;
      void api.appPreview(appID, dark, request.signal, appCovers.get(coverKey)?.etag, phone).then((result) => {
        if (request.signal.aborted || !result) return;
        const url = URL.createObjectURL(result.blob);
        keepAppCover(coverKey, { url, etag: result.etag });
        setCover({ url });
      }).catch((failure: unknown) => {
        if (request.signal.aborted || isConnectionFailure(failure)) return;
        keepAppCover(coverKey);
        setCover(undefined);
      });
    };
    const stop = sessionID && observeAppPreview(sessionID, appID, load);
    const resume = () => { if (document.visibilityState === "visible") load(); };
    setCover(appCovers.get(coverKey));
    load();
    document.addEventListener("visibilitychange", resume);
    return () => {
      controller.abort();
      if (stop) stop();
      document.removeEventListener("visibilitychange", resume);
    };
  }, [sessionID, appID, dark, phone, coverKey]);
  return cover?.url;
}
