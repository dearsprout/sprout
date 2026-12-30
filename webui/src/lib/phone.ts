import { nativeSurface } from "./native-shell.ts";

/**
 * What counts as a phone. The phone layout is portrait only, as the iOS app: a phone on its side keeps that layout (and
 * whatever is being typed in it) behind the "turn it upright" page of index.html instead of getting the desktop one.
 * The Mac client's quick chat is narrower than any phone query and still a desktop surface.
 */
export const phoneQuery = nativeSurface === "quick" ? "not all" : "(max-width: 767px), (orientation: landscape) and (pointer: coarse) and (max-width: 960px) and (max-height: 500px)";

export const isPhone = () => window.matchMedia?.(phoneQuery).matches ?? false;

/** Holds a phone upright where the browser can: Android, in a Home Screen app or full screen. iOS has no such call. */
export function lockPortrait() {
  if (!isPhone()) return;
  const orientation = screen.orientation as (ScreenOrientation & { lock?: (kind: "portrait") => Promise<void> }) | undefined;
  try {
    orientation?.lock?.("portrait").catch(() => { /* Not allowed in a browser tab. */ });
  } catch { /* Not supported. */ }
}
