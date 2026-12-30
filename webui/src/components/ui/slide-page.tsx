import { useLayoutEffect, useRef } from "react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

const push = { duration: 320, easing: "cubic-bezier(0.32, 0.72, 0, 1)" } as const;
const pop = { ...push, duration: 260, fill: "forwards" } as const;
const frames = [{ transform: "translateX(100%)" }, { transform: "translateX(0)" }];

function still() {
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

/**
 * A page pushed over its parent (iOS navigation push): header and content slide in together from the right, over the
 * page they came from, and slide out again before `close` runs. `children` gets that closing action for its back
 * button and Escape. `motion={false}` shows and closes it at once.
 */
export function SlidePage({ close, motion = true, className, children }: {
  close: () => void; motion?: boolean; className?: string; children: (dismiss: () => void) => ReactNode;
}) {
  const page = useRef<HTMLDivElement>(null);
  const moving = useRef<Animation>(undefined);
  const closing = useRef(false);

  useLayoutEffect(() => {
    if (motion && !still()) moving.current = page.current?.animate?.(frames, push);
    return () => { moving.current?.cancel(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  function dismiss() {
    if (closing.current) return;
    if (!motion || still() || !page.current?.animate) {
      close();
      return;
    }
    closing.current = true;
    if (moving.current?.playState === "running") moving.current.reverse();
    else moving.current = page.current.animate([...frames].reverse(), pop);
    void moving.current.finished.then(() => {
      // A reversed push keeps no end state: hide the page until it is gone.
      if (page.current) page.current.style.visibility = "hidden";
      close();
    }, () => { closing.current = false; });
  }

  return <div className="absolute inset-0 z-20 overflow-hidden">
    <div ref={page} className={cn("flex size-full min-h-0 min-w-0 flex-col bg-[#fcfcfc] text-stone-950 shadow-[-8px_0_24px_#0000000f] max-md:bg-[#f8f8f8] dark:bg-[#171717] dark:text-[#f4f4f4]", className)}>
      {children(dismiss)}
    </div>
  </div>;
}
