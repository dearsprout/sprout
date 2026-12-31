import { useEffect, useRef } from "react";

/**
 * Bridge to the Sprout Mac client (clients/macos). Contract in docs/tech/clients/macos.md:
 * - The shell injects `window.sproutNative` before the page loads and marks `<html data-native-shell="macos">`.
 * - Native → page: `sprout-native` window events with `{ type: "command", command }`.
 * - Page → native: `window.sproutNative.post({ type, ... })`.
 * In a normal browser every call here is a no-op.
 */
export type NativeCommand =
  | "chat" | "search" | "searchChats" | "togglePanels" | "shortcuts" | "settings"
  | "feed" | "ideas" | "goals" | "library" | "focusComposer" | "voiceCall" | "dictate" | "splitChat" | "createApp" | "report" | "help";

type NativeMessage =
  | { type: "ready"; surface: NativeSurface }
  | { type: "appearance"; value: "light" | "dark" | "system" }
  | { type: "dragRegions"; height: number; exclude: [number, number, number, number][] }
  /** Quick chat: the part of the page that is drawn, `[x, y, width, height]` from the top left. Clicks elsewhere pass through. */
  | { type: "quickChat"; solid: [number, number, number, number] }
  /** The press now under way moves the window. */
  | { type: "dragWindow" }
  /** Quick chat: the composer is up and takes files; the shell answers with a `files` event when some are waiting. */
  | { type: "filesReady" }
  | { type: "openMain" }
  | { type: "dismiss" }
  | { type: "openClientSettings" }
  | { type: "notify"; title: string; body: string; targetKind?: "session" | "feed" }
  | { type: "prefs.get" }
  | { type: "prefs.set"; key: string; value: unknown }
  | { type: "permission.request"; kind: string }
  | { type: "update.check" | "update.status" }
  | { type: "service.change" };

export type NativeSurface = "main" | "quick";

type Bridge = { platform: "macos"; version: string; sparkle?: boolean; surface: NativeSurface; post: (message: NativeMessage) => void };

function bridge(): Bridge | undefined {
  return (window as unknown as { sproutNative?: Bridge }).sproutNative;
}

/** True inside the Mac client. Menu key equivalents belong to the native menu there. */
export const nativeShell = typeof window !== "undefined" && Boolean(bridge());
export const nativeUpdates = nativeShell && bridge()?.sparkle === true;
export const nativeVersion = nativeShell ? bridge()?.version : undefined;

/** `?surface=quick` loads the compact quick-chat page in the Mac client's floating panel. */
export const nativeSurface: NativeSurface = typeof window !== "undefined"
  && (bridge()?.surface === "quick" || new URLSearchParams(window.location?.search).get("surface") === "quick") ? "quick" : "main";

export function postNative(message: NativeMessage) {
  bridge()?.post(message);
}

/** Tells the shell the first real screen is on display, so it can fade out its launch layer. Sent once. */
let readySent = false;
export function announceReady() {
  if (readySent) return;
  readySent = true;
  // Two frames: the first commits React's DOM, the second is what the user sees.
  requestAnimationFrame(() => requestAnimationFrame(() => postNative({ type: "ready", surface: nativeSurface })));
}

export function useNativeCommands(handle: (command: NativeCommand) => void) {
  const latest = useRef(handle);
  latest.current = handle;
  useEffect(() => {
    if (!nativeShell) return;
    const listener = (event: Event) => {
      const detail = (event as CustomEvent<{ type?: string; command?: NativeCommand }>).detail;
      if (detail?.type === "command" && detail.command) latest.current(detail.command);
    };
    window.addEventListener("sprout-native", listener);
    return () => window.removeEventListener("sprout-native", listener);
  }, []);
}

/**
 * Reports the draggable title strip: the top `height` points of the window, minus every element marked
 * `data-no-drag` or any button/link/input inside `[data-drag-region]`. The shell turns the rest into a window-drag area.
 */
export function useDragRegions(deps: unknown[]) {
  useEffect(() => {
    if (!nativeShell) return;
    let frame = 0;
    let lastRegions = "";
    const report = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        const height = 52;
        const exclude: [number, number, number, number][] = [];
        document.querySelectorAll<HTMLElement>("button, a, input, textarea, select, [role=button], [data-no-drag]").forEach((element) => {
          const rect = element.getBoundingClientRect();
          if (rect.width === 0 || rect.bottom <= 0 || rect.top >= height) return;
          if (getComputedStyle(element).visibility === "hidden") return;
          exclude.push([Math.round(rect.left), Math.round(rect.top), Math.round(rect.width), Math.round(rect.height)]);
        });
        // CSS pixels; the shell multiplies by its page zoom. Unchanged layouts are not re-sent.
        const key = JSON.stringify(exclude);
        if (key === lastRegions) return;
        lastRegions = key;
        postNative({ type: "dragRegions", height, exclude });
      });
    };
    report();
    const observer = new ResizeObserver(report);
    observer.observe(document.body);
    const mutations = new MutationObserver(report);
    mutations.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["class", "style", "hidden"] });
    window.addEventListener("resize", report);
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
      mutations.disconnect();
      window.removeEventListener("resize", report);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
}

/**
 * Keeps the native window chrome (title bar, launch layer, quick chat) on the page's appearance setting.
 * The preference is sent, not the resolved colour: forcing the app to light or dark would stop the page from
 * ever seeing the system switch again while it follows the system.
 */
if (nativeShell) {
  let last = "";
  const sync = () => {
    let preference: string | null = null;
    try { preference = localStorage.getItem("sprout.appearance"); } catch { /* storage blocked: follow the system */ }
    const value = preference === "light" || preference === "dark" ? preference : "system";
    if (value === last) return;
    last = value;
    postNative({ type: "appearance", value });
  };
  sync();
  new MutationObserver(sync).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
}
