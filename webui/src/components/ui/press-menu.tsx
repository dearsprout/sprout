import { ContextMenu } from "radix-ui";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { CSSProperties, PointerEvent, ReactElement, ReactNode } from "react";
import { createPortal } from "react-dom";
import { useCanvasDim } from "@/lib/canvas";
import { tapHaptic } from "@/lib/haptics";
import { cn } from "@/lib/utils";

export const pressMenuPanel = "sprout-menu z-[62] min-w-40 rounded-[22px] border border-black/10 bg-white/95 p-1.5 text-[15px] text-[#101010] shadow-xl backdrop-blur-lg dark:border-white/14 dark:bg-[#262626]/95 dark:text-[#f4f4f4]";
export const pressMenuRow = "flex min-h-11 cursor-default items-center gap-3 rounded-xl px-3 outline-none data-[disabled]:opacity-50 data-[highlighted]:bg-stone-100 dark:data-[highlighted]:bg-[#2c2c2e]";
export const pressMenuDestructive = "text-rose-700 dark:text-rose-300";
/** For the pressed element: a long press selects no text and shows no system preview. */
export const pressable = "select-none [-webkit-touch-callout:none]";

/** About the system long press. More movement than `slop` is a scroll or a drag. */
const holdTime = 450;
const slop = 10;
/** Between the lifted element and its menu, and from both to the edges of the screen. */
const gap = 10;
const edge = 12;
/** The way there and back. */
const settle = 260;

/**
 * How the pressed element is lifted. `card`: a list row on a white card a little wider than the row. `capsule`: the
 * same with round ends and the row's own width. `tile`: as it is, for something that already has a surface.
 */
export type PressLift = "card" | "capsule" | "tile";
type Box = { left: number; top: number; width: number; height: number };
type Lifted = { source: HTMLElement; row: Box; card: Box; end: boolean };

function measure(source: HTMLElement, lift: PressLift): Lifted {
  const { left, top, width, height } = source.getBoundingClientRect();
  const row = { left, top, width, height };
  if (lift !== "card") return { source, row, card: row, end: left + width / 2 > window.innerWidth / 2 && width < window.innerWidth * 0.6 };
  const start = Math.max(8, left - 16);
  return { source, row, card: { left: start, top, width: Math.min(window.innerWidth - 8, left + width + 16) - start, height }, end: false };
}

/**
 * A menu on a long press or right click over `children`. A long press works as iOS `contextMenu`: the element shrinks a
 * little under the finger, then lifts off the blurred page with the menu below it, moving up when the menu needs the
 * room; the finger can slide straight onto an item. A right click opens the menu at the pointer. The click that ends
 * the long press is dropped, so it does not also activate what was pressed.
 */
export function PressMenu({ label, items, lift = "card", onPress, onDrag, disabled, children }: {
  label: string; items: ReactNode; lift?: PressLift; onPress?: (element: HTMLElement) => void;
  /** A long press that moves on closes the menu and drags the element instead of sliding onto an item. */
  onDrag?: (element: HTMLElement, event: PointerEvent, start: { x: number; y: number }) => void; disabled?: boolean; children: ReactElement;
}) {
  const trigger = useRef<HTMLElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [lifted, setLifted] = useState<Lifted>();
  const [shift, setShift] = useState(0);
  const press = useRef<{ id: number; x: number; y: number; timer: number; raised: boolean; moved: boolean; item?: HTMLElement }>(undefined);
  /** From the moment the menu opens until the next press starts. */
  const opened = useRef(false);
  /** The event below is ours: it only tells the menu where to open. */
  const placing = useRef(false);

  function release() {
    const current = press.current;
    if (!current) return;
    window.clearTimeout(current.timer);
    press.current = undefined;
    trigger.current?.closest("[data-testid=sprout-mobile-shell]")?.removeAttribute("data-gesture-claimed");
    if (trigger.current) trigger.current.style.scale = "";
  }

  function raise() {
    const element = trigger.current;
    const current = press.current;
    if (!element || !current || current.raised) return;
    window.clearTimeout(current.timer);
    current.raised = true;
    // The drawer leaves the finger alone from here on.
    element.closest("[data-testid=sprout-mobile-shell]")?.setAttribute("data-gesture-claimed", "");
    element.style.transition = "none";
    element.style.scale = "";
    const next = measure(element, lift);
    element.style.transition = "";
    tapHaptic();
    setShift(0);
    setLifted(next);
    placing.current = true;
    element.dispatchEvent(new MouseEvent("contextmenu", {
      bubbles: true, cancelable: true, clientX: next.end ? next.card.left + next.card.width : next.card.left, clientY: next.card.top + next.card.height + gap,
    }));
    placing.current = false;
  }

  // A lifted element does not scroll the page. React's own touch listeners are passive.
  useEffect(() => {
    const element = trigger.current;
    if (!element) return;
    const hold = (event: TouchEvent) => { if (press.current?.raised && event.cancelable) event.preventDefault(); };
    element.addEventListener("touchmove", hold, { passive: false });
    return () => element.removeEventListener("touchmove", hold);
  }, []);
  useEffect(() => release, []);

  const settled = useCallback(() => setLifted(undefined), []);

  function slide(event: PointerEvent) {
    const current = press.current;
    if (!current || current.id !== event.pointerId) return;
    if (!current.moved && Math.hypot(event.clientX - current.x, event.clientY - current.y) > slop) {
      if (!current.raised) return release();
      if (onDrag && trigger.current) {
        event.stopPropagation();
        const { x, y } = current;
        release();
        setOpen(false);
        // At once: the row follows the finger from here, so its copy does not travel back.
        setLifted(undefined);
        onDrag(trigger.current, event, { x, y });
        return;
      }
      current.moved = true;
    }
    if (!current.raised || !current.moved) return;
    event.stopPropagation();
    const item = document.elementFromPoint(event.clientX, event.clientY)?.closest<HTMLElement>("[role=menuitem]");
    const next = item && menu.current?.contains(item) && !item.hasAttribute("data-disabled") ? item : undefined;
    if (next === current.item) return;
    current.item = next;
    (next ?? menu.current)?.focus({ preventScroll: true });
  }

  return <ContextMenu.Root modal={false} onOpenChange={(next) => { if (next) opened.current = true; setOpen(next); }} open={open}>
    <ContextMenu.Trigger asChild ref={trigger as React.Ref<HTMLSpanElement>} disabled={disabled}
      onPointerDownCapture={(event) => { opened.current = false; onPress?.(event.currentTarget); }}
      onPointerDown={(event) => {
        // A button inside that opens its own menu on the press has taken it.
        if (disabled || event.defaultPrevented || event.pointerType === "mouse" || !event.isPrimary) return;
        // Only the menu's own long press reads this; the browser still sees an ordinary press.
        (event as { defaultPrevented: boolean }).defaultPrevented = true;
        release();
        const element = event.currentTarget;
        press.current = { id: event.pointerId, x: event.clientX, y: event.clientY, raised: false, moved: false, timer: window.setTimeout(raise, holdTime) };
        if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
        element.style.transition = "scale 300ms ease-out 130ms";
        element.style.scale = "0.97";
      }}
      onPointerMove={slide}
      onPointerUp={(event) => {
        const current = press.current;
        if (current?.id !== event.pointerId) return;
        release();
        if (current.raised) current.item?.click();
      }}
      onPointerCancel={(event) => { if (press.current?.id === event.pointerId) release(); }}
      onContextMenuCapture={(event) => {
        if (placing.current) return;
        onPress?.(event.currentTarget);
        // Android sends its own long press.
        if (!press.current) return;
        event.preventDefault();
        event.stopPropagation();
        raise();
      }}
      // Lifting the finger would otherwise move the focus back to the pressed element, which closes the menu.
      onTouchEndCapture={(event) => { if (opened.current) event.preventDefault(); }}
      onClickCapture={(event) => {
        if (event.detail !== 0 && opened.current) {
          event.preventDefault();
          event.stopPropagation();
        }
      }}>
      {children}
    </ContextMenu.Trigger>
    {lifted && <LiftedElement lifted={lifted} lift={lift} open={open} menu={menu} place={setShift} close={() => setOpen(false)} settled={settled} />}
    <ContextMenu.Portal>
      <ContextMenu.Content ref={menu} aria-label={label} collisionPadding={edge}
        {...(lifted ? {
          side: "bottom" as const, align: lifted.end ? "end" as const : "start" as const, sideOffset: 0, avoidCollisions: false,
          style: { translate: `0 ${shift}px`, transformOrigin: lifted.end ? "top right" : "top left" } as CSSProperties,
          onCloseAutoFocus: (event: Event) => event.preventDefault(),
        } : undefined)}
        className={cn(pressMenuPanel, lifted && "z-[72] min-w-[232px] rounded-[26px] text-[17px] leading-[22px] motion-safe:transition-[translate] motion-safe:duration-[260ms] motion-safe:ease-[cubic-bezier(0.25,1,0.5,1)]")}>
        {items}
      </ContextMenu.Content>
    </ContextMenu.Portal>
  </ContextMenu.Root>;
}

/**
 * The blurred page and a copy of the pressed element above it; the element itself is hidden until the copy is back. The
 * page stays covered that long too, so the tap that closes the menu lands on nothing else.
 */
function LiftedElement({ lifted: { source, row, card, end }, lift, open, menu, place, close, settled }: {
  lifted: Lifted; lift: PressLift; open: boolean; menu: React.RefObject<HTMLDivElement | null>; place: (shift: number) => void; close: () => void; settled: () => void;
}) {
  const insets = useRef<HTMLDivElement>(null);
  const holder = useRef<HTMLDivElement>(null);
  const [target, setTarget] = useState({ y: 0, scale: 0.97 });
  useCanvasDim("rgb(0 0 0 / 0.16)");

  useLayoutEffect(() => {
    const copy = source.cloneNode(true) as HTMLElement;
    for (const node of [copy, ...copy.querySelectorAll<HTMLElement>("[id],[data-testid]")]) {
      node.removeAttribute("id");
      node.removeAttribute("data-testid");
    }
    const look = getComputedStyle(source);
    copy.style.cssText += `;margin:0;width:${row.width}px;height:${row.height}px;scale:none;transition:none;opacity:1`;
    if (holder.current) Object.assign(holder.current.style, { color: look.color, fontSize: look.fontSize, lineHeight: look.lineHeight, fontFamily: look.fontFamily });
    holder.current?.replaceChildren(copy);
    source.style.opacity = "0";
    return () => { source.style.opacity = ""; };
  }, [source, row]);

  // Everything between the safe areas has to fit: a tall element shrinks, one near the bottom moves up.
  useLayoutEffect(() => {
    if (!open) { setTarget({ y: 0, scale: 1 }); return; }
    const frame = requestAnimationFrame(() => {
      const safe = insets.current && getComputedStyle(insets.current);
      const top = parseFloat(safe?.paddingTop ?? "0") + edge;
      const bottom = window.innerHeight - parseFloat(safe?.paddingBottom ?? "0") - edge - gap - (menu.current?.offsetHeight ?? 0);
      const scale = Math.min(1, Math.max(0.3, (bottom - top) / card.height));
      const y = Math.max(top, Math.min(card.top, bottom - card.height * scale)) - card.top;
      setTarget({ y, scale });
      place(y - card.height * (1 - scale));
    });
    return () => cancelAnimationFrame(frame);
  }, [open, card, menu, place]);

  useEffect(() => {
    if (open) return;
    const timer = window.setTimeout(settled, settle);
    return () => window.clearTimeout(timer);
  }, [open, settled]);

  return createPortal(<div data-testid="press-menu-lifted" data-state={open ? "open" : "closed"} className="group/lift contents">
    <div ref={insets} aria-hidden="true" onClick={close} onContextMenu={(event) => event.preventDefault()}
      className={cn("pointer-events-auto fixed inset-0 z-[70] touch-none bg-black/[0.16] pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)] backdrop-blur-[10px] motion-safe:transition-opacity motion-safe:duration-[240ms] motion-safe:animate-[sprout-fade-in_240ms_ease-out] dark:bg-black/45",
        !open && "opacity-0")} />
    <div aria-hidden="true" inert style={{ left: card.left, top: card.top, width: card.width, height: card.height, translate: `0 ${target.y}px`, scale: String(target.scale), transformOrigin: end ? "top right" : "top left" }}
      className={cn("pointer-events-none fixed z-[71] motion-safe:transition-[translate,scale,background-color] motion-safe:duration-[260ms] motion-safe:ease-[cubic-bezier(0.25,1,0.5,1)]",
        lift !== "tile" && cn("overflow-hidden", lift === "capsule" ? "rounded-full" : "rounded-[24px]",
          open ? "bg-[#fcfcfc] dark:bg-[#292929]" : "bg-transparent"))}>
      <div ref={holder} style={{ marginInlineStart: row.left - card.left }} />
    </div>
  </div>, document.body);
}

export function PressMenuDivider() {
  return <ContextMenu.Separator className="mx-2 my-1 h-px bg-stone-200 dark:bg-[#3a3a3a]" />;
}
