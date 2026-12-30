import { useEffect, useLayoutEffect, useRef } from "react";

export function useFeedScroll(onTail: () => boolean) {
  const root = useRef<HTMLDivElement>(null);
  const callback = useRef(onTail);
  useLayoutEffect(() => { callback.current = onTail; }, [onTail]);

  useEffect(() => {
    let scroll = root.current?.parentElement;
    while (scroll && !/^(auto|scroll)$/.test(getComputedStyle(scroll).overflowY)) scroll = scroll.parentElement;
    if (!scroll) return;
    const container = scroll;
    let consumed = false;
    let lastInput = 0;
    let touchY: number | undefined;
    const resetGap = 320;

    function checkTail() {
      if (consumed || performance.now() - lastInput > resetGap) return;
      if (container.scrollHeight - container.scrollTop - container.clientHeight <= 36 && callback.current()) consumed = true;
    }

    function direction(down: boolean) {
      if (!down) {
        lastInput = 0;
        consumed = false;
        return;
      }
      const now = performance.now();
      if (now - lastInput > resetGap) consumed = false;
      lastInput = now;
      checkTail();
    }

    function wheel(event: WheelEvent) {
      if (!event.ctrlKey && event.deltaY) direction(event.deltaY > 0);
    }

    function touchStart(event: TouchEvent) {
      touchY = event.touches.length === 1 ? event.touches[0].clientY : undefined;
      consumed = false;
    }

    function touchMove(event: TouchEvent) {
      const start = touchY;
      if (start === undefined || event.touches.length !== 1) return;
      const distance = start - event.touches[0].clientY;
      if (Math.abs(distance) < 10) return;
      touchY = event.touches[0].clientY;
      direction(distance > 0);
    }

    function key(event: KeyboardEvent) {
      if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey
        || (event.target instanceof Element && event.target.closest("input,textarea,select,button,a,[contenteditable]"))) return;
      if (["ArrowDown", "PageDown", "End"].includes(event.key) || event.key === " " && !event.shiftKey) direction(true);
      else if (["ArrowUp", "PageUp", "Home"].includes(event.key) || event.key === " " && event.shiftKey) direction(false);
    }

    container.addEventListener("wheel", wheel, { passive: true });
    container.addEventListener("touchstart", touchStart, { passive: true });
    container.addEventListener("touchmove", touchMove, { passive: true });
    container.addEventListener("scroll", checkTail, { passive: true });
    container.addEventListener("keydown", key);
    return () => {
      container.removeEventListener("wheel", wheel);
      container.removeEventListener("touchstart", touchStart);
      container.removeEventListener("touchmove", touchMove);
      container.removeEventListener("scroll", checkTail);
      container.removeEventListener("keydown", key);
    };
  }, []);

  return root;
}
