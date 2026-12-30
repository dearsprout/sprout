import { useCallback, useState } from "react";
import type { ReactNode } from "react";
import { ArrowLeft } from "./icons";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle, sheetContentMotion, sheetOverlayMotion } from "@/components/ui/dialog";
import { Glyph } from "@/components/ui/glyph";
import { useDetents } from "@/components/ui/use-detents";
import { cn } from "@/lib/utils";

/** The floating 44 px close and back buttons of iOS `SheetCircleButton`: the page scrolls under them. */
export function SheetCircle({ back = false, label, className, disabled, onClick }: { back?: boolean; label: string; className?: string; disabled?: boolean; onClick: () => void }) {
  return <Button type="button" variant="glass" size="icon-lg" aria-label={label} disabled={disabled} onClick={onClick}
    className={cn("absolute z-10 rounded-full", back ? "start-4 top-3.5" : "end-4 top-3.5", className)}>
    {back ? <ArrowLeft aria-hidden="true" className="size-5" strokeWidth={1.75} /> : <Glyph name="close" size={24} />}
  </Button>;
}

/** The mark at the top of a sheet that can be dragged. */
export function Grabber() {
  return <span aria-hidden="true" className="pointer-events-none absolute start-1/2 top-[6px] z-10 h-[5px] w-9 -translate-x-1/2 rounded-full bg-black/20 dark:bg-white/25" />;
}

const canvas = "bg-[#fcfcfc] dark:bg-[#1c1c1e]";
/** iOS `Token.grouped`: the grey under white cards. */
export const groupedCanvas = "bg-[#f2f2f4] dark:bg-[#1c1c1e]";
const scroller = "min-h-0 flex-1 overflow-y-auto overscroll-contain";

/**
 * A phone sheet that rises from the bottom edge to `rest` of the screen (half by default, 1 for iOS `.large`) and, when
 * it `grows`, can be pulled up to `.large`. `page` is pushed over the content from the right; the content below keeps
 * its scroll position. `rest="content"` is as high as the content (iOS `fittedSheet`), up to `.large`. Mounted while open.
 */
export function DetentSheet({ title, description, close, closeLabel, rest: wanted = 0.52, grows = wanted !== "content" && wanted < 1, locked = false, grabber = true, scrolls = true, header, footer, page, back, grouped = false, children, ...props }: {
  title: string; description: string; close: () => void;
  /** Names the round close button; without it the sheet's `header` closes it. */
  closeLabel?: string;
  rest?: number | "content"; grows?: boolean; locked?: boolean; grabber?: boolean;
  /** false when the content brings its own scrolling. */
  scrolls?: boolean;
  /** Stays above the scrolling content. */
  header?: ReactNode;
  /** Stays below it. */
  footer?: ReactNode;
  /** For a page of cards. */
  grouped?: boolean;
  page?: ReactNode; back?: { label: string; onClick: () => void };
  children: ReactNode; "data-testid"?: string; "data-theme"?: string;
}) {
  const [sheet, setSheet] = useState<HTMLDivElement | null>(null);
  const [height, setHeight] = useState(0);
  const fits = wanted === "content";
  const measure = useCallback((node: HTMLDivElement | null) => {
    if (!node) return;
    const read = () => setHeight(node.offsetHeight);
    // The first height is where the sheet opens, not a way to go from the default one.
    const surface = node.closest<HTMLElement>("[data-slot=dialog-content]");
    if (surface) surface.style.transition = "none";
    read();
    requestAnimationFrame(() => requestAnimationFrame(() => { if (surface) surface.style.transition = ""; }));
    const observer = new ResizeObserver(read);
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  // Past this share the sheet is as good as `.large`, whose height leaves out the status bar.
  const share = height ? height / window.innerHeight : 0.52;
  const rest = !fits ? wanted : share > 0.9 ? 1 : share;
  const detents = useDetents(sheet, { rest, grows, locked, close });
  // The pushed page stays drawn while it slides away.
  const [shownPage, setShownPage] = useState(page);
  if (page && page !== shownPage) setShownPage(page);
  const pushed = Boolean(page);
  const slide = "absolute inset-0 flex flex-col motion-safe:transition-[translate,opacity,visibility] motion-safe:duration-[340ms] motion-safe:ease-[cubic-bezier(0.32,0.72,0,1)]";
  return <Dialog open onOpenChange={(open) => { if (!open && !locked) close(); }}>
    <DialogContent ref={setSheet} motion={false} showCloseButton={false} data-testid={props["data-testid"]} data-theme={props["data-theme"]}
      overlayProps={{ className: cn("bg-black/20 dark:bg-black/45", sheetOverlayMotion) }}
      onOpenAutoFocus={(event) => {
        // A field that asked for the focus keeps it.
        event.preventDefault();
        const content = event.currentTarget;
        if (content instanceof HTMLElement && !content.contains(document.activeElement)) content.focus({ preventScroll: true });
      }}
      style={detents.style} className={cn(detents.className, "block text-[#101010] dark:text-[#f4f4f4]", grouped ? groupedCanvas : canvas, sheetContentMotion)}>
      <DialogTitle className="sr-only">{title}</DialogTitle>
      <DialogDescription className="sr-only">{description}</DialogDescription>
      <div inert={pushed} className={cn(slide, pushed && "-translate-x-1/4 opacity-60")}>
        {scrolls ? <div className={scroller} onScroll={(event) => detents.scrolled(event.currentTarget.scrollTop)}>{fits ? <div ref={measure}>{children}</div> : children}</div> : children}
        {footer}
        {header}
        {closeLabel && <SheetCircle label={closeLabel} disabled={locked} onClick={close} />}
      </div>
      {back && <div inert={!pushed} className={cn(slide, canvas, !pushed && "invisible translate-x-full")}>
        <div className={scroller} onScroll={(event) => detents.scrolled(event.currentTarget.scrollTop)}>{shownPage}</div>
        <SheetCircle back label={back.label} onClick={back.onClick} />
      </div>}
      {grabber && <Grabber />}
    </DialogContent>
  </Dialog>;
}
