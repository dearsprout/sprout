import { useEffect, useRef, useState } from "react";
import type { CSSProperties } from "react";

/** From the innermost scrolling element under the finger up to the sheet: whether all of them are at their top. */
function atTop(target: EventTarget | null, sheet: HTMLElement) {
  for (let node = target instanceof Element ? target : null; node && node !== sheet; node = node.parentElement) {
    if (node.scrollTop > 0) return false;
  }
  return true;
}

/** Raises a sheet with a field in it above the keyboard. */
export function useKeyboardLift(sheet: HTMLElement | null) {
  useEffect(() => {
    const view = window.visualViewport;
    if (!sheet || !view) return;
    const lift = () => {
      const hidden = view.scale === 1 ? Math.round(document.documentElement.clientHeight - view.height - view.offsetTop) : 0;
      const keyboard = hidden > 80;
      sheet.style.bottom = keyboard ? `${hidden}px` : "";
      sheet.style.maxHeight = keyboard ? `${Math.round(view.height) - 10}px` : "";
    };
    view.addEventListener("resize", lift);
    view.addEventListener("scroll", lift);
    return () => { view.removeEventListener("resize", lift); view.removeEventListener("scroll", lift); };
  }, [sheet]);
}

/**
 * The heights of a phone sheet, as iOS `.presentationDetents`: it opens at `rest` (a share of the screen; 1 is `.large`,
 * which leaves a gap under the status bar), an upward drag or scroll takes it to `.large` when it `grows`, and a
 * downward drag from the top of its content shrinks and then closes it. A sheet with a field in it rises with the
 * keyboard. `locked` leaves out the drag while work is running.
 */
export function useDetents(sheet: HTMLElement | null, { rest, grows, locked, close }: {
  rest: number; grows: boolean; locked: boolean; close: () => void;
}) {
  const [grown, setGrown] = useState(false);
  const full = rest >= 1;
  const large = full || grown;
  const now = useRef({ large, locked, close });
  now.current = { large, locked, close };

  useEffect(() => {
    if (!sheet) return;
    const node = sheet;
    let drag: { x: number; y: number; height: number; base: number; free: boolean; mode?: "sheet" | "content"; last: number; time: number; speed: number } | undefined;
    function start(event: TouchEvent) {
      if (event.touches.length > 1) { settle(); return; }
      if (now.current.locked) return;
      const touch = event.touches[0];
      // A sheet stacked on this one is its React child, never its DOM child, so every touch here is this sheet's own.
      drag = { x: touch.clientX, y: touch.clientY, height: node.offsetHeight, base: full ? node.offsetHeight : window.innerHeight * rest,
        free: atTop(event.target, node), last: touch.clientY, time: event.timeStamp, speed: 0 };
    }
    function move(event: TouchEvent) {
      if (!drag || drag.mode === "content") return;
      const touch = event.touches[0];
      const down = touch.clientY - drag.y;
      if (!drag.mode) {
        const across = Math.abs(touch.clientX - drag.x);
        if (Math.abs(down) < 4 && across < 4) return;
        drag.mode = across <= Math.abs(down) && (down < 0 ? grows && !now.current.large : drag.free) ? "sheet" : "content";
        if (drag.mode === "content") return;
        node.style.transition = "none";
      }
      if (event.cancelable) event.preventDefault();
      drag.speed = (touch.clientY - drag.last) / Math.max(1, event.timeStamp - drag.time);
      drag.last = touch.clientY;
      drag.time = event.timeStamp;
      const height = Math.min(grows ? window.innerHeight - 10 : drag.base, drag.height - down);
      node.style.height = `${Math.max(drag.base, height)}px`;
      node.style.translate = `0 ${Math.max(0, drag.base - height)}px`;
    }
    function end(event: TouchEvent) {
      if (!drag) return;
      const { mode, height: from, base, y, last, time, speed } = drag;
      drag = undefined;
      if (mode !== "sheet") return;
      const height = from - (last - y);
      const flick = event.type === "touchend" && event.timeStamp - time < 80 ? speed : 0;
      if (event.type === "touchend" && (height < base * 0.75 || flick > 0.5 && height < base * 1.05)) {
        now.current.close();
        // Something may still ask before it closes; the sheet then goes back up.
        requestAnimationFrame(() => { if (node.isConnected && node.dataset.state === "open") settle(); });
        return;
      }
      if (grows) setGrown(flick < -0.5 || flick <= 0.5 && height > (base + window.innerHeight) / 2);
      settle();
    }
    /** Hands the height back to the classes, which move it to the nearest detent. */
    function settle() {
      drag = undefined;
      node.style.transition = "";
      node.style.height = "";
      node.style.translate = "";
    }
    node.addEventListener("touchstart", start, { passive: true });
    node.addEventListener("touchmove", move, { passive: false });
    node.addEventListener("touchend", end);
    node.addEventListener("touchcancel", end);
    return () => {
      node.removeEventListener("touchstart", start);
      node.removeEventListener("touchmove", move);
      node.removeEventListener("touchend", end);
      node.removeEventListener("touchcancel", end);
    };
  }, [sheet, rest, full, grows]);

  useKeyboardLift(sheet);

  return {
    /** A wheel or keyboard scroll has no drag, so it grows the sheet too. */
    scrolled(top: number) { if (grows && top > 8) setGrown(true); },
    style: { "--sheet-rest": `${rest * 100}dvh` } as CSSProperties,
    /** Placement, height and the way between two heights; the surface is the caller's. Bars inside start at the sheet's own top. */
    className: `inset-x-0 top-auto bottom-0 left-0 w-full max-w-none translate-x-0 translate-y-0 overflow-hidden rounded-t-[28px] rounded-b-none p-0 ring-0 [--bar-inset:14px] [--top-inset:14px] motion-safe:transition-[height,translate,bottom,max-height] motion-safe:duration-[340ms] motion-safe:ease-[cubic-bezier(0.25,1,0.5,1)] ${large
      ? "h-[calc(100dvh-env(safe-area-inset-top)-10px)]" : "h-[var(--sheet-rest)]"}`,
  };
}
