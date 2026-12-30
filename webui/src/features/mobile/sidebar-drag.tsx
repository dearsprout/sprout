import { useEffect, useRef, useState } from "react";
import type { PointerEvent as ReactPointerEvent, RefObject } from "react";
import { createPortal } from "react-dom";
import type { TabSlot } from "./tab-layout";

/** Hold time before a sidebar row lifts (about the system long press). */
const holdTime = 450;
/** Movement allowed while holding; more is a scroll or a drawer drag. */
const holdSlop = 8;

type Pending = { pointerId: number; item: TabSlot; title: string; x: number; y: number; timer: number; row: HTMLElement };
type Lifted = {
  pointerId: number; item: TabSlot; title: string; x: number; y: number; target?: TabSlot;
  /** Where the press started and the row's box then, so the lifted capsule keeps the finger's spot on the row. */
  startX: number; startY: number; left: number; top: number; width: number; height: number;
};

/**
 * Long-press a sidebar row and drag it: the row lifts as a white capsule the
 * width of the row, and a tab row takes the place of the row under the finger at once (`reorder`), so the rows
 * in between slide aside. An app or a displaced page is inserted where it is dropped (`drop`).
 * While a row is lifted the shell carries `data-gesture-claimed`, so the drawer drag and page scroll stay out.
 */
export function useSidebarRowDrag(container: RefObject<HTMLElement | null>, drop: (item: TabSlot, target: TabSlot) => void,
  reorder?: (item: TabSlot, target: TabSlot) => boolean) {
  const pending = useRef<Pending>(undefined);
  const [lifted, setLifted] = useState<Lifted>();
  const liftedRef = useRef<Lifted>(undefined);
  const suppressClick = useRef(0);
  liftedRef.current = lifted;

  function shell() {
    return container.current?.closest<HTMLElement>("[data-testid=sprout-mobile-shell]") ?? container.current;
  }

  function clearPending() {
    if (!pending.current) return;
    window.clearTimeout(pending.current.timer);
    pending.current = undefined;
  }

  function release() {
    shell()?.removeAttribute("data-gesture-claimed");
    setLifted(undefined);
  }

  // A lifted row must not scroll the sidebar on touch screens.
  useEffect(() => {
    const element = container.current;
    if (!element) return;
    const block = (event: TouchEvent) => { if (liftedRef.current && event.cancelable) event.preventDefault(); };
    element.addEventListener("touchmove", block, { passive: false });
    return () => element.removeEventListener("touchmove", block);
  }, [container]);

  useEffect(() => () => {
    clearPending();
    shell()?.removeAttribute("data-gesture-claimed");
  }, []);

  function targetAt(x: number, y: number) {
    const row = document.elementFromPoint(x, y)?.closest<HTMLElement>("[data-slot-drop]");
    return row && container.current?.contains(row) ? row.dataset.slotDrop as TabSlot : undefined;
  }

  function lift(row: HTMLElement, pointerId: number, item: TabSlot, title: string, start: { x: number; y: number }, now = start) {
    try { row.setPointerCapture(pointerId); } catch { /* The pointer may already be gone. */ }
    shell()?.setAttribute("data-gesture-claimed", "");
    const box = row.getBoundingClientRect();
    const next: Lifted = { pointerId, item, title, x: now.x, y: now.y, target: targetAt(now.x, now.y),
      startX: start.x, startY: start.y, left: box.left, top: box.top, width: box.width, height: box.height };
    // The touch event that follows this very move already has to know, or the browser takes it for a scroll.
    liftedRef.current = next;
    setLifted(next);
  }

  /** `menu`: a `PressMenu` around the row takes the long press of a finger and hands it over with `lift` once it moves. */
  function bind(item: TabSlot, title: string, enabled = true, menu = false) {
    if (!enabled) return {};
    return {
      "data-slot-drag": item,
      "aria-description": "长按拖动调整标签。键盘可按 Alt 加数字 1 到 5 移到对应位置。",
      onKeyDown(event: React.KeyboardEvent<HTMLElement>) {
        if (!event.altKey || !/^[1-5]$/.test(event.key)) return;
        const rows = container.current?.querySelectorAll<HTMLElement>("[data-slot-drop]");
        const target = rows?.[Number(event.key) - 1]?.dataset.slotDrop as TabSlot | undefined;
        if (!target) return;
        event.preventDefault(); event.stopPropagation();
        drop(item, target);
      },
      onPointerDown(event: ReactPointerEvent<HTMLElement>) {
        if (!event.isPrimary || event.button !== 0 || liftedRef.current || menu && event.pointerType !== "mouse") return;
        clearPending();
        const row = event.currentTarget;
        const { pointerId, clientX: x, clientY: y } = event;
        const timer = window.setTimeout(() => {
          const start = pending.current;
          if (!start || start.pointerId !== pointerId) return;
          pending.current = undefined;
          navigator.vibrate?.(8);
          lift(start.row, pointerId, start.item, start.title, start);
        }, holdTime);
        pending.current = { pointerId, item, title, x, y, timer, row };
      },
      onPointerMove(event: ReactPointerEvent<HTMLElement>) {
        const start = pending.current;
        if (start?.pointerId === event.pointerId && Math.hypot(event.clientX - start.x, event.clientY - start.y) > holdSlop) clearPending();
        const current = liftedRef.current;
        if (current?.pointerId !== event.pointerId) return;
        event.preventDefault();
        const target = targetAt(event.clientX, event.clientY);
        // A tab row moves as soon as the finger is over another tab row; the row under the finger is then itself.
        const moved = target !== undefined && target !== current.item && reorder?.(current.item, target);
        setLifted({ ...current, x: event.clientX, y: event.clientY, target: moved ? current.item : target });
      },
      onPointerUp(event: ReactPointerEvent<HTMLElement>) {
        if (pending.current?.pointerId === event.pointerId) clearPending();
        const current = liftedRef.current;
        if (current?.pointerId !== event.pointerId) return;
        suppressClick.current = performance.now() + 400;
        const target = targetAt(event.clientX, event.clientY);
        release();
        if (target && target !== current.item) drop(current.item, target);
      },
      onPointerCancel(event: ReactPointerEvent<HTMLElement>) {
        if (pending.current?.pointerId === event.pointerId) clearPending();
        if (liftedRef.current?.pointerId === event.pointerId) release();
      },
      ...menu ? {} : {
        onContextMenu(event: ReactPointerEvent<HTMLElement> | React.MouseEvent<HTMLElement>) {
          // The long press lifts the row instead of opening the browser's menu.
          event.preventDefault();
        },
      },
      onClickCapture(event: React.MouseEvent<HTMLElement>) {
        if (performance.now() > suppressClick.current) return;
        suppressClick.current = 0;
        event.preventDefault();
        event.stopPropagation();
      },
    };
  }

  const preview = lifted && typeof document !== "undefined" ? createPortal(
    <div aria-hidden="true" data-testid="sidebar-drag-preview"
      style={{ left: lifted.left + lifted.x - lifted.startX, top: lifted.top + lifted.y - lifted.startY, width: lifted.width, height: lifted.height }}
      className="pointer-events-none fixed z-[60] flex items-center rounded-full bg-white px-3.5 text-[17px] font-medium text-[#101010] shadow-[0_5px_14px_#00000024] dark:bg-[#323232] dark:text-[#f4f4f4]">
      {lifted.title}
    </div>, document.body) : null;

  return { bind, lift, lifted: lifted?.item, target: lifted?.target, preview };
}
