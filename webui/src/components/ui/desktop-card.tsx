import { useState } from "react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle } from "./dialog";
import { useDialogPane } from "./dialog-pane";
import { Glyph } from "./glyph";
import { ArrowLeft } from "./icons";

/** The round white buttons at the top of a desktop card. */
export const cardControl = "grid size-8 shrink-0 place-items-center rounded-full bg-white text-[#111112] shadow-[0_1px_3px_#11111214,0_2px_12px_#11111214] outline-none hover:bg-[#f7f7f8] focus-visible:ring-2 focus-visible:ring-sky-700 disabled:opacity-50 dark:bg-[#333335] dark:text-[#f2f2f4] dark:hover:bg-[#3c3c3f]";
/** A desktop card's surface, for a dialog that draws its own content. */
export const desktopCard = "flex max-h-[min(85dvh,860px)] w-[calc(100%-48px)] flex-col gap-0 overflow-hidden rounded-[32px] bg-[#fcfcfc] p-0 text-[15px] leading-[22px] text-[#111112] shadow-[0_6px_16px_#11111229,0_8px_32px_#1111121f] ring-0 dark:bg-[#232325] dark:text-[#f2f2f4]";
export const cardOverlay = { className: "bg-black/10 dark:bg-black/45" };
/** The blue answer at the end of a card. */
export const cardAction = "flex h-11 w-full items-center justify-center gap-2 rounded-full bg-[#0264d4] px-5 text-[15px] font-medium text-white outline-offset-2 hover:bg-[#0264d4]/90 focus-visible:outline-2 focus-visible:outline-sky-700 disabled:bg-[#e5e5e5] disabled:text-[#676c6c] dark:bg-[#1478e0] dark:disabled:bg-[#3a3a3a] dark:disabled:text-[#adadad]";

/** The card's first line stays in place while the content under it scrolls. */
export function CardHeader({ title, back, actions, locked = false, className }: { title: ReactNode; back?: () => void; actions?: ReactNode; locked?: boolean; className?: string }) {
  return <div className={cn("flex shrink-0 items-start gap-2 ps-6 pe-4 pt-4 pb-3", className)}>
    {back && <button type="button" aria-label="返回" title="返回" onClick={back} className={cn(cardControl, "-ms-2")}><ArrowLeft aria-hidden="true" className="size-5" /></button>}
    <DialogTitle className="m-0 flex min-h-8 min-w-0 flex-1 items-center py-[3px] text-[18px] leading-[26px] font-semibold wrap-anywhere">{title}</DialogTitle>
    {actions}
    <DialogClose disabled={locked} aria-label="关闭" title="关闭" className={cardControl}><Glyph name="close" size={20} /></DialogClose>
  </div>;
}

/**
 * A desktop card over a light dim. Opened from a page it covers only that page (`DialogPaneProvider`): the rail and the
 * chat beside it still answer, and a press on the dim, Escape or the close button ends it.
 */
export function CardDialog({ close, locked = false, className, children, ...props }: {
  close: () => void; locked?: boolean; className: string; children: ReactNode; "data-testid"?: string;
}) {
  const pane = useDialogPane();
  const [before] = useState(() => document.activeElement as HTMLElement | null);
  return <Dialog open modal={!pane} onOpenChange={(open) => { if (!open && !locked) close(); }}>
    <DialogContent showCloseButton={false} pane={pane} overlayProps={cardOverlay} className={cn(desktopCard, className)}
      onInteractOutside={pane ? (event) => event.preventDefault() : undefined}
      onCloseAutoFocus={pane ? (event) => {
        // The focus goes back to what opened the card, unless something else has it by now.
        event.preventDefault();
        if (document.activeElement === document.body && before?.isConnected) before.focus({ preventScroll: true });
      } : undefined} {...props}>
      {children}
    </DialogContent>
  </Dialog>;
}

/** A desktop dialog: a card over a light dim, its title and round buttons above the scrolling content. */
export function DesktopCard({ title, description, actions, footer, close, locked = false, className, children, ...props }: {
  title: ReactNode; description: string; actions?: ReactNode; footer?: ReactNode; close: () => void; locked?: boolean; className: string; children: ReactNode; "data-testid"?: string;
}) {
  return <CardDialog close={close} locked={locked} className={className} {...props}>
    <CardHeader title={title} actions={actions} locked={locked} />
    <DialogDescription className="sr-only">{description}</DialogDescription>
    <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-6 pb-6">{children}</div>
    {footer && <div className="shrink-0 px-6 pt-2 pb-5">{footer}</div>}
  </CardDialog>;
}
