import { useCallback, useLayoutEffect, useRef, useState } from "react";
import type { MouseEvent, PointerEvent, ReactNode } from "react";
import { Dialog, DialogContent, DialogDescription, DialogTitle, dialogContentMotion, sheetContentMotion, sheetOverlayMotion } from "@/components/ui/dialog";
import { useKeyboardLift } from "@/components/ui/use-detents";
import { isPhone } from "@/lib/phone";
import { cn } from "@/lib/utils";

/** iOS `SheetActionStyle` and `SheetCancelStyle`: the filled capsule at the end of a sheet, and the plain choice under it. */
const action = "flex min-h-12 w-full items-center justify-center gap-2 rounded-full px-5 py-2 text-center text-[17px] font-semibold outline-offset-2 transition-opacity focus-visible:outline-2 focus-visible:outline-sky-700 active:opacity-80 dark:focus-visible:outline-sky-400";
const inactive = "disabled:bg-[#e5e5e5] disabled:bg-none disabled:text-stone-500 dark:disabled:bg-[#3a3a3a] dark:disabled:text-[#adadad]";
export const sheetAction = cn(action, inactive, "bg-linear-to-r from-[#0063d3] to-[#4253e3] text-white");
const sheetDanger = cn(action, inactive, "bg-linear-to-r from-[#c02038] to-[#c01e4b] text-white");
export const sheetCancel = cn(action, "text-[#101010] disabled:opacity-40 dark:text-[#f4f4f4]");


/**
 * One card of content with its actions: on phones it rises from the bottom edge, is as high as its content, and is
 * dragged down to close; on wider screens it is a dialog. Mounted while open. `locked` keeps it open during work.
 * `form` is for fields: the sheet rises with the keyboard and has no drag. `grabber` leaves out only the mark.
 */
export function BottomSheet({ title, description, close, locked = false, form = false, grabber = true, children, ...props }: {
  title: string; description: string; close: () => void; locked?: boolean; form?: boolean; grabber?: boolean; children: ReactNode; "data-testid"?: string; "data-theme"?: string;
}) {
  const [sheet] = useState(isPhone);
  const [scrolls, setScrolls] = useState(false);
  const content = useRef<HTMLDivElement>(null);
  const [node, setNode] = useState<HTMLDivElement | null>(null);
  const attach = useCallback((element: HTMLDivElement | null) => { content.current = element; setNode(element); }, []);
  useKeyboardLift(sheet && form ? node : null);
  const drag = useSheetDrag(close);
  const draggable = sheet && !form && !locked && !scrolls;
  // A sheet taller than the screen scrolls; the drag would take that gesture.
  useLayoutEffect(() => {
    const element = content.current;
    if (element) setScrolls(element.scrollHeight > element.clientHeight + 1);
  });
  return <Dialog open onOpenChange={(open) => { if (!open && !locked) close(); }}>
    <DialogContent ref={attach} motion={!sheet} showCloseButton={false} data-testid={props["data-testid"]} data-theme={props["data-theme"]} {...(draggable ? drag : undefined)}
      overlayProps={{ className: sheet ? cn("bg-black/20 dark:bg-black/45", sheetOverlayMotion) : undefined }}
      onOpenAutoFocus={(event) => {
        event.preventDefault();
        content.current?.focus({ preventScroll: true });
      }}
      className={cn("block overflow-y-auto overscroll-contain bg-[#fcfcfc] px-[22px] text-[15px] leading-5 text-[#101010] ring-0 dark:bg-[#292929] dark:text-[#f4f4f4]", sheet
        ? "inset-x-0 top-auto bottom-0 left-0 max-h-[calc(100dvh-env(safe-area-inset-top)-10px)] w-full max-w-none translate-x-0 translate-y-0 rounded-t-[32px] rounded-b-none pt-[34px] pb-[max(16px,env(safe-area-inset-bottom))] shadow-[0_-2px_24px_#00000014]"
        : "max-h-[calc(100dvh-64px)] max-w-[420px] rounded-[28px] pt-7 pb-4", draggable && "touch-none", sheet ? sheetContentMotion : dialogContentMotion)}>
      {sheet && !form && grabber && <span aria-hidden="true" className="absolute start-1/2 top-[7px] h-[5px] w-9 -translate-x-1/2 rounded-full bg-black/20 dark:bg-white/25" />}
      <DialogTitle className="sr-only">{title}</DialogTitle>
      <DialogDescription className="sr-only">{description}</DialogDescription>
      {children}
    </DialogContent>
  </Dialog>;
}

/** iOS `ConfirmationSheet`: asks before something that is taken away. It stays open, and cannot be closed, while `confirm` runs. */
export function ConfirmSheet({ title, message, action: label, cancel = "取消", pending = false, safe = false, error, close, confirm, testID, theme }: {
  title: string; message: string; action: string; cancel?: string; pending?: boolean; /** Blue instead of red: nothing is lost. */ safe?: boolean; error?: string; close: () => void; confirm: () => void; testID?: string; theme?: "dark";
}) {
  return <BottomSheet title={title} description={message} close={close} locked={pending} data-testid="confirm-sheet" data-theme={theme}>
    <div className="flex flex-col gap-[18px]">
      <p aria-hidden="true" className="text-[20px] leading-6 font-semibold wrap-anywhere">{title}</p>
      <p aria-hidden="true" className="whitespace-pre-line wrap-anywhere">{message}</p>
      {error && <p role="alert" className="text-[13px] leading-[18px] text-[#c02038] dark:text-[#ff5a66]">{error}</p>}
      <div className="mt-1 flex flex-col gap-1">
        <button type="button" className={safe ? sheetAction : sheetDanger} disabled={pending} aria-busy={pending} data-testid={testID} onClick={confirm}>
          {pending && <Spinner />}{label}
        </button>
        <button type="button" className={sheetCancel} disabled={pending} onClick={close}>{cancel}</button>
      </div>
    </div>
  </BottomSheet>;
}

export function Spinner({ className }: { className?: string }) {
  return <span aria-hidden="true" className={cn("size-[18px] shrink-0 rounded-full border-2 border-current border-t-transparent opacity-80 motion-safe:animate-spin", className)} />;
}

/**
 * iOS sheets follow a downward drag and close past a quarter of their height or on a quick flick; otherwise they
 * settle back. The offset uses `translate`, apart from the entrance and exit `transform`, so the exit starts where
 * the finger left the sheet. A tap that ends a drag does not choose a row.
 */
export function useSheetDrag(close: () => void) {
  const state = useRef<{ pointer: number; start: number; offset: number; time: number; velocity: number; moved: boolean }>(undefined);
  const dragged = useRef(false);
  return {
    onPointerDown(event: PointerEvent<HTMLDivElement>) {
      if (event.pointerType === "mouse" || !event.isPrimary) return;
      dragged.current = false;
      state.current = { pointer: event.pointerId, start: event.clientY, offset: 0, time: event.timeStamp, velocity: 0, moved: false };
      event.currentTarget.style.transition = "none";
    },
    onPointerMove(event: PointerEvent<HTMLDivElement>) {
      const drag = state.current;
      if (!drag || drag.pointer !== event.pointerId) return;
      const offset = Math.max(0, event.clientY - drag.start);
      if (!drag.moved && offset < 6) return;
      if (!drag.moved) {
        drag.moved = true;
        event.currentTarget.setPointerCapture(event.pointerId);
      }
      drag.velocity = (offset - drag.offset) / Math.max(1, event.timeStamp - drag.time);
      drag.time = event.timeStamp;
      drag.offset = offset;
      event.currentTarget.style.translate = `0 ${offset}px`;
    },
    onPointerUp(event: PointerEvent<HTMLDivElement>) { release(event, false); },
    onPointerCancel(event: PointerEvent<HTMLDivElement>) { release(event, true); },
    onClickCapture(event: MouseEvent<HTMLDivElement>) {
      if (!dragged.current) return;
      dragged.current = false;
      event.preventDefault();
      event.stopPropagation();
    },
  };

  function release(event: PointerEvent<HTMLDivElement>, cancelled: boolean) {
    const drag = state.current;
    if (!drag || drag.pointer !== event.pointerId) return;
    state.current = undefined;
    if (!drag.moved) return;
    dragged.current = true;
    const sheet = event.currentTarget;
    // A flick: still moving down quickly when the finger lifted (px per ms).
    const flick = event.timeStamp - drag.time < 80 && drag.velocity > 0.5;
    if (!cancelled && (drag.offset > sheet.offsetHeight / 4 || flick)) {
      close();
      return;
    }
    sheet.style.transition = "translate 240ms cubic-bezier(0.25, 1, 0.5, 1)";
    sheet.style.translate = "";
  }
}
