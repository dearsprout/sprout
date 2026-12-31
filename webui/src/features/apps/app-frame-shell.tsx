import { createContext, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ReactNode, RefObject } from "react";
import { Loading } from "@/components/ui/feedback";
import { blend, canvasColor, useCanvasCover } from "@/lib/canvas";
import { useBrowserDark } from "@/lib/browser-theme";
import { rememberAppBackdrop, appBackdrop } from "./app-backdrop";
import { term } from "@/lib/skin-theme";

/** Space a page leaves free at its top and bottom edges, in CSS pixels (`sprout.app.insets`). */
export type AppInsets = { top: number; bottom: number; hasTabBar?: boolean };
export const AppTabBar = createContext(false);

/**
 * Measures the bars the surrounding surface declares (`--sprout-app-top`, `--sprout-app-bottom`) in pixels. The
 * page runs under those bars and pads its content by these values. `latest` is read when a page is built.
 */
export function useAppInsets() {
  const hasTabBar = useContext(AppTabBar);
  const [upper, setUpper] = useState<HTMLSpanElement | null>(null);
  const [lower, setLower] = useState<HTMLSpanElement | null>(null);
  const [value, setValue] = useState<AppInsets>({ top: 0, bottom: 0 });
  const latest = useRef(value);
  useLayoutEffect(() => {
    if (!upper || !lower) return;
    const measure = () => {
      const next = { hasTabBar, top: upper.getBoundingClientRect().height, bottom: lower.getBoundingClientRect().height };
      if (next.hasTabBar === latest.current.hasTabBar && next.top === latest.current.top && next.bottom === latest.current.bottom) return;
      latest.current = next;
      setValue(next);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(upper);
    observer.observe(lower);
    return () => observer.disconnect();
  }, [upper, lower, hasTabBar]);
  const probes = <>
    <span ref={setUpper} aria-hidden="true" className="invisible absolute start-0 top-0 h-[var(--sprout-app-top,0px)] w-px" />
    <span ref={setLower} aria-hidden="true" className="invisible absolute start-0 bottom-0 h-[var(--sprout-app-bottom,0px)] w-px" />
  </>;
  return { value, latest, probes };
}

/**
 * Follows an app's page from loading to display. The page reports its background (`sprout.app.background`) once it
 * has the host's theme; the colour continues behind the status bar and is kept for the next opening. Returns true
 * from then on, so the page appears already in its own colours; a page that reports nothing appears shortly after
 * loading.
 */
export function useAppReveal(frame: RefObject<HTMLIFrameElement | null>, appID: string, ready: boolean) {
  const [color, setColor] = useState<string>();
  const [revealed, setRevealed] = useState(false);
  useEffect(() => {
    if (!ready) return;
    function report({ source, data }: MessageEvent<unknown>) {
      if (!frame.current || source !== frame.current.contentWindow || typeof data !== "object" || !data) return;
      const { type, color: next } = data as { type?: unknown; color?: unknown };
      if (type !== "sprout.app.background") return;
      if (typeof next === "string" && CSS.supports("color", next)) {
        const painted = blend(canvasColor(), next);
        setColor(painted);
        if (painted) rememberAppBackdrop(appID, painted);
      }
      setRevealed(true);
    }
    window.addEventListener("message", report);
    const timer = window.setTimeout(() => setRevealed(true), 400);
    return () => { window.removeEventListener("message", report); window.clearTimeout(timer); };
  }, [frame, appID, ready]);
  useCanvasCover(color);
  return revealed;
}

/** Put this in the stage while an app is loading: the stage shows one loading note for all steps. */
export function AppPending() {
  return <span data-app-pending="" hidden />;
}

/**
 * The surface an app's page appears on: the background the app had last time, and a loading note when opening takes
 * long. It stays through every loading step, so nothing changes on screen until the page itself fades in.
 */
export function AppStage({ appID, children }: { appID: string; children: ReactNode }) {
  const dark = useBrowserDark();
  const backdrop = useMemo(() => appBackdrop(appID, dark), [appID, dark]);
  useCanvasCover(backdrop);
  return <div className="group/app relative flex min-h-0 min-w-0 flex-1 flex-col" style={{ backgroundColor: backdrop }}>
    <div className="pointer-events-none invisible absolute inset-0 grid place-items-center opacity-0 transition-[opacity,visibility] duration-200 group-has-[[data-app-pending]]/app:visible group-has-[[data-app-pending]]/app:opacity-100">
      <Loading label={`正在打开${term.app}`} />
    </div>
    {children}
  </div>;
}
