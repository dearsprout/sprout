import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";

/** Marks the assistant's avatar at the top of a page, with its name plate. A toast opens below it. */
export const avatarChrome = { "data-avatar-chrome": "" };

/** The bottom edge of an avatar a toast at the top centre would cover, or undefined where there is none. */
function avatarEdge(toast: HTMLElement) {
  const { left, right, height } = toast.getBoundingClientRect();
  let edge: number | undefined;
  for (const avatar of document.querySelectorAll<HTMLElement>("[data-avatar-chrome]")) {
    const box = avatar.getBoundingClientRect();
    if (!box.width || !box.height || box.top > height + 24 || box.bottom <= 0 || box.right <= left || box.left >= right || covered(avatar, box)) continue;
    edge = Math.max(edge ?? 0, box.bottom);
  }
  return edge;
}

/** Whether a page or dialog with a solid background lies over the avatar. */
function covered(avatar: HTMLElement, box: DOMRect) {
  for (const element of document.elementsFromPoint(box.left + box.width / 2, Math.max(0, box.top) + 4)) {
    if (avatar.contains(element) || element.contains(avatar)) return false;
    const { backgroundColor, opacity } = getComputedStyle(element);
    const alpha = /(?:,|\/)\s*([\d.]+)(%?)\)$/.exec(backgroundColor.startsWith("rgb(") ? "" : backgroundColor);
    if (backgroundColor !== "transparent" && Number(opacity) > 0.9 && (!alpha || Number(alpha[1]) / (alpha[2] ? 100 : 1) > 0.9)) return true;
  }
  return false;
}

function Toast({ text }: { text: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const [top, setTop] = useState<number>();
  useLayoutEffect(() => setTop(avatarEdge(ref.current!)), []);
  return createPortal(<div ref={ref} style={{ top: top === undefined ? "calc(var(--top-inset, 0px) + 8px)" : top + 8 }}
    className="pointer-events-none fixed start-1/2 z-[90] w-max max-w-[calc(100%-48px)] -translate-x-1/2">
    <p role="status" data-testid="toast"
      className="rounded-[20px] bg-[#292929]/92 px-4 py-2.5 text-center text-[15px] leading-5 text-white shadow-[0_2px_12px_#00000029] dark:bg-[#4d4d52]/96 motion-safe:animate-[sprout-toast-in_200ms_ease-out]">{text}</p>
  </div>, document.body);
}

/** One short notice at a time, at the top centre as on iOS (`toast(_:)`). Long texts stay long enough to read. */
export function useToast() {
  const [toast, setToast] = useState<{ text: string; key: number }>();
  useEffect(() => {
    if (!toast) return;
    const timer = window.setTimeout(() => setToast(undefined), Math.min(8000, Math.max(2000, toast.text.length * 110)));
    return () => window.clearTimeout(timer);
  }, [toast]);
  const show = useCallback((text: string) => setToast((last) => ({ text, key: (last?.key ?? 0) + 1 })), []);
  return { show, view: toast && <Toast key={toast.key} text={toast.text} /> };
}
