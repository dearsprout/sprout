import { useEffect, useRef } from "react";
import type { RefObject } from "react";
import { beginDrawerDrag, drawerOffset, moveDrawerDrag, settleDrawerDrag } from "./drawer-gesture";
import type { DrawerDrag } from "./drawer-gesture";

type Options = {
  open: boolean;
  enabled: boolean;
  /** The drawer width in pixels. */
  width: () => number;
  /** Follows the finger; `undefined` hands the position back to the open/closed classes. */
  track: (offset: number | undefined, dragging?: boolean) => void;
  settle: (open: boolean) => void;
};

/**
 * Edge drag to open and drag to close for the mobile drawer.
 *
 * Touches use native listeners: a vertical scroll is left to the browser, and `touchmove` is
 * cancelled only after the first 12 px proved horizontal. Mouse and pen use pointer events.
 * A cancelled touch puts the drawer back where it was. The click that can follow a drag is dropped.
 */
export function useDrawerDrag(shell: RefObject<HTMLElement | null>, options: Options) {
  const latest = useRef(options);
  latest.current = options;

  useEffect(() => {
    const element = shell.current;
    if (!element) return;
    let drag: DrawerDrag | undefined;
    let pointerID: number | undefined;
    let suppressClickUntil = 0;
    let frozen = false;

    function releasePosition() {
      if (!frozen) return;
      frozen = false;
      latest.current.track(undefined);
    }

    function begin(x: number, y: number) {
      const { open, enabled, width } = latest.current;
      if (!enabled) return undefined;
      const surface = element!.querySelector<HTMLElement>("[data-mobile-surface]");
      // Tailwind uses the independent CSS translate property; transform alone is often "none".
      const offset = surface ? surface.getBoundingClientRect().left - element!.getBoundingClientRect().left : 0;
      const next = beginDrawerDrag(x - element!.getBoundingClientRect().left, y, performance.now(), { open, width: width(), offset });
      // Freeze the visible position at contact, before waiting for direction intent.
      // Otherwise the transition keeps moving while startOffset still points to an earlier frame.
      if (next && offset > 0) {
        frozen = true;
        latest.current.track(offset, false);
      }
      return next;
    }

    function move(x: number, y: number) {
      if (!drag) return false;
      // A long-pressed sidebar row owns this touch; leave the drawer where it is.
      if (drag.phase !== "tracking" && element!.hasAttribute("data-gesture-claimed")) {
        drag = { ...drag, phase: "ignored" };
        releasePosition();
        return false;
      }
      drag = moveDrawerDrag(drag, x - element!.getBoundingClientRect().left, y, performance.now());
      if (drag.phase === "ignored") releasePosition();
      if (drag.phase !== "tracking") return false;
      frozen = true;
      latest.current.track(drawerOffset(drag));
      return true;
    }

    function finish(cancelled: boolean) {
      const ended = drag;
      drag = undefined;
      pointerID = undefined;
      releasePosition();
      if (ended?.phase !== "tracking") return;
      suppressClickUntil = performance.now() + 400;
      latest.current.settle(cancelled ? ended.open : settleDrawerDrag(ended, performance.now()));
    }

    function touchStart(event: TouchEvent) {
      if (event.touches.length !== 1) {
        finish(true);
        return;
      }
      const touch = event.touches[0];
      drag = begin(touch.clientX, touch.clientY);
    }

    function touchMove(event: TouchEvent) {
      if (!drag || event.touches.length !== 1) return;
      const tracking = drag.phase === "tracking";
      const touch = event.touches[0];
      if (!tracking && !event.cancelable) {
        // The browser already scrolls this touch; leave it alone.
        drag = { ...drag, phase: "ignored" };
        releasePosition();
        return;
      }
      const start = drag;
      if (move(touch.clientX, touch.clientY)) {
        event.preventDefault();
      } else if (drag?.phase === "pending") {
        // Keep the browser from claiming a sideways pan before the direction is decided.
        // Vertical-leaning moves are not cancelled, so scrolling starts as usual.
        const dx = Math.abs(touch.clientX - element!.getBoundingClientRect().left - start.startX);
        const dy = Math.abs(touch.clientY - start.startY);
        if (dx > dy) event.preventDefault();
      }
    }

    function touchEnd(event: TouchEvent) {
      if (event.touches.length === 0) finish(false);
    }

    function touchCancel() {
      finish(true);
    }

    function pointerDown(event: PointerEvent) {
      if (event.pointerType === "touch" || event.button !== 0 || !event.isPrimary) return;
      drag = begin(event.clientX, event.clientY);
      pointerID = drag && event.pointerId;
    }

    function pointerMove(event: PointerEvent) {
      if (event.pointerId !== pointerID || !drag) return;
      const wasTracking = drag.phase === "tracking";
      if (!move(event.clientX, event.clientY)) return;
      if (!wasTracking) element!.setPointerCapture(event.pointerId);
      event.preventDefault();
    }

    function pointerEnd(event: PointerEvent) {
      if (event.pointerId !== pointerID) return;
      finish(event.type === "pointercancel");
    }

    function click(event: MouseEvent) {
      if (performance.now() > suppressClickUntil) return;
      suppressClickUntil = 0;
      event.preventDefault();
      event.stopPropagation();
    }

    element.addEventListener("touchstart", touchStart, { passive: true });
    element.addEventListener("touchmove", touchMove, { passive: false });
    element.addEventListener("touchend", touchEnd);
    element.addEventListener("touchcancel", touchCancel);
    element.addEventListener("pointerdown", pointerDown);
    element.addEventListener("pointermove", pointerMove);
    element.addEventListener("pointerup", pointerEnd);
    element.addEventListener("pointercancel", pointerEnd);
    element.addEventListener("click", click, true);
    return () => {
      releasePosition();
      element.removeEventListener("touchstart", touchStart);
      element.removeEventListener("touchmove", touchMove);
      element.removeEventListener("touchend", touchEnd);
      element.removeEventListener("touchcancel", touchCancel);
      element.removeEventListener("pointerdown", pointerDown);
      element.removeEventListener("pointermove", pointerMove);
      element.removeEventListener("pointerup", pointerEnd);
      element.removeEventListener("pointercancel", pointerEnd);
      element.removeEventListener("click", click, true);
    };
  }, [shell]);
}
