import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { SmilePlus, Star, StarOff } from "@/components/ui/icons";
import type { LucideIcon } from "lucide-react";
import { createPortal } from "react-dom";
import { AlertCard } from "@/components/ui/alert-card";
import { Glyph } from "@/components/ui/glyph";
import type { GlyphName } from "@/components/ui/glyph";
import { useCanvasDim } from "@/lib/canvas";
import { shareFile, ShareFailure } from "@/lib/download-file";
import { cn } from "@/lib/utils";
import {
  computeMessageMenuPlacement,
  defaultMenuWidth,
  defaultRowHeight,
  menuGap,
  reactionBarHeight,
} from "./message-menu-layout";
import type { MenuViewport, MessageMenuPlacement } from "./message-menu-layout";
import { copyPlainText } from "./copy-text";
import { quickReactions } from "./message-reaction";
import { useStickers } from "@/features/stickers/stickers";

const EmojiPicker = lazy(() => import("./emoji-picker"));

export const deleteExplainedKey = "sprout.messageDeleteExplained.v1";

// iOS MessageMenu: its glyphs at 22 points.
type Action = { id: string; title: string; glyph?: GlyphName; icon?: LucideIcon; destructive?: boolean; run: () => void };

function currentViewport() {
  const vv = window.visualViewport;
  return vv
    ? { left: vv.offsetLeft, top: vv.offsetTop, width: vv.width, height: vv.height }
    : { left: 0, top: 0, width: window.innerWidth, height: window.innerHeight };
}

/**
 * Long-press overlay for a message, matching iOS MessageMenu. The page is dimmed by one full-screen scrim with no
 * cut-outs; the pressed bubble itself (the same DOM node, never a clone) is raised above it in the top layer and
 * moved with `transform` when the bar above or the actions below need room, then returns to rest on close. A message
 * taller than that room starts at its first line and scrolls over the whole screen together with the bar; the actions
 * float over it until it is scrolled. A long press on the raised text selects it. The
 * bubble is the only part of its row that is raised, so cards and toolbars around it stay dimmed. Bar, actions and
 * bubble all use viewport coordinates from one measurement, so what is drawn is what receives the touch.
 */
export function MessageMenu({
  anchor,
  scrollContainer,
  own,
  text,
  card = false,
  file,
  sticker,
  onFavorite,
  onAddSticker,
  selecting,
  onSelectText,
  onSelectionStart,
  selectedReaction,
  onReact,
  onReply,
  onDelete,
  close,
}: {
  anchor: HTMLElement;
  scrollContainer?: HTMLElement | null;
  own: boolean;
  text: string;
  /** A page inside the message: it can be answered and shared, and has no text to copy or select. */
  card?: boolean;
  /** The message is this file, which 分享 hands over. */
  file?: { url: string; name: string };
  /** The menu is about this sticker. */
  sticker?: string;
  onFavorite?: (id: string, favorite: boolean) => void;
  /** 添加为表情包, for a message with one picture. */
  onAddSticker?: () => void;
  selecting: boolean;
  /** 选择: selects the whole message. */
  onSelectText: () => void;
  /** The user selected some of the text with a long press. */
  onSelectionStart: () => void;
  selectedReaction?: string;
  onReact?: (emoji: string) => Promise<void>;
  onReply?: () => void;
  onDelete?: () => void;
  close: () => void;
}) {
  const barRef = useRef<HTMLDivElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const layerRef = useRef<HTMLDivElement>(null);
  /** A long message was scrolled: the actions stay away for the rest of this menu, as on iOS. */
  const [scrolled, setScrolled] = useState(false);
  /** Kept while the menu is hidden for a selection, so the bubble stays under the finger. */
  const menuHeight = useRef<number>(undefined);
  const [emojiOpen, setEmojiOpen] = useState(false);
  const [reactionFailed, setReactionFailed] = useState(false);
  const [actionError, setActionError] = useState("");
  const [pending, setPending] = useState(false);
  const submitting = useRef(false);
  /** Kept for the second tap a browser asks for when the file took a while. */
  const loaded = useRef<Blob>(undefined);
  const alive = useRef(true);
  // The press that opened the menu is still down when it appears. If the bubble then moves to make room, lifting
  // that finger lands on the scrim or a menu row; only presses that start after the menu opened may activate it.
  // Keyboard activation (click with detail 0) always counts.
  const pressedSinceOpen = useRef(false);
  useEffect(() => {
    const mark = () => { pressedSinceOpen.current = true; };
    document.addEventListener("pointerdown", mark, true);
    return () => document.removeEventListener("pointerdown", mark, true);
  }, []);
  const deliberate = (event: { detail: number }) => event.detail === 0 || pressedSinceOpen.current;
  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);

  const actions: Action[] = [];
  // One deleted from the stickers stays in the chat and can no longer be kept.
  const kept = useStickers().stickers?.find(({ id }) => id === sticker);
  if (onReply) actions.push({ id: "reply", title: "回复", glyph: "reply", run: () => { onReply(); close(); } });
  if (!card) actions.push({ id: "copy", title: "复制", glyph: "copy", run: () => { void copyText(); } });
  if (!card) actions.push({ id: "select", title: "选择", glyph: "select", run: () => onSelectText() });
  if (kept && onFavorite) actions.push({ id: "favorite", title: kept.favorite ? "取消收藏" : "收藏", icon: kept.favorite ? StarOff : Star, run: () => { onFavorite(kept.id, !kept.favorite); close(); } });
  if (!sticker && onAddSticker) actions.push({ id: "sticker", title: "添加为表情包", icon: SmilePlus, run: () => { onAddSticker(); close(); } });
  if (own) {
    if (onDelete) actions.push({ id: "delete", title: "删除", glyph: "trash", destructive: true, run: () => { onDelete(); close(); } });
  } else if (!sticker && (file || text)) {
    actions.push({ id: "share", title: "分享", glyph: "share", run: () => { void (file ? handOver(file) : shareText()); } });
  }

  const actionCount = actions.length;
  const hasReactions = Boolean(onReact);

  const measurePlacement = useCallback((): MessageMenuPlacement => {
    const viewport = currentViewport();
    const card = restingBox(anchor, own);
    const scrollRect = scrollContainer?.getBoundingClientRect();
    const measuredBarWidth = barRef.current?.offsetWidth ?? viewport.width - 32;
    const measuredBarHeight = barRef.current?.offsetHeight ?? reactionBarHeight;
    const measuredMenuWidth = menuRef.current?.offsetWidth ?? defaultMenuWidth;
    if (menuRef.current) menuHeight.current = menuRef.current.offsetHeight;
    const measuredMenuHeight = menuHeight.current ?? (actionCount * defaultRowHeight + 12);
    return computeMessageMenuPlacement({
      card,
      viewport,
      scrollBounds: scrollRect ? { top: scrollRect.top, bottom: scrollRect.bottom } : undefined,
      own,
      hasReactions,
      barWidth: measuredBarWidth,
      barHeight: measuredBarHeight,
      menuWidth: measuredMenuWidth,
      menuHeight: measuredMenuHeight,
    });
  }, [actionCount, anchor, hasReactions, own, scrollContainer]);

  const [placement, setPlacement] = useState<MessageMenuPlacement>(() => measurePlacement());

  const syncLayout = useCallback(() => {
    if (!anchor.isConnected) return;
    const next = measurePlacement();
    const viewport = currentViewport();
    if (next.scrolls) {
      keepRow(anchor);
      openScroll(anchor, own, next, viewport, viewport.top + viewport.height - next.menuTop + menuGap);
    } else {
      followRow(anchor, own);
      anchor.style.transform = next.shiftY ? `translate3d(0, ${next.shiftY}px, 0)` : "";
    }
    setPlacement((prev) => (
      prev.cardTop === next.cardTop
      && prev.scrolls === next.scrolls
      && prev.shiftY === next.shiftY
      && prev.barLeft === next.barLeft
      && prev.barTop === next.barTop
      && prev.menuLeft === next.menuLeft
      && prev.menuTop === next.menuTop
    ) ? prev : next);
  }, [anchor, measurePlacement, own]);

  useLayoutEffect(() => {
    anchor.setAttribute("data-message-lifted", "");
    raise(anchor);
    syncLayout();
    layerRef.current?.showPopover();

    const observer = new ResizeObserver(syncLayout);
    observer.observe(anchor);
    for (const block of blocks(anchor)) observer.observe(block);
    if (barRef.current) observer.observe(barRef.current);
    if (menuRef.current) observer.observe(menuRef.current);
    if (scrollContainer) observer.observe(scrollContainer);

    const vv = window.visualViewport;
    vv?.addEventListener("resize", syncLayout);
    vv?.addEventListener("scroll", syncLayout);
    window.addEventListener("resize", syncLayout);

    return () => {
      observer.disconnect();
      vv?.removeEventListener("resize", syncLayout);
      vv?.removeEventListener("scroll", syncLayout);
      window.removeEventListener("resize", syncLayout);
      if (scrolls(anchor)) closeScroll(anchor, own);
      anchor.style.removeProperty("transform");
      // Stay above the scrim while the bubble slides back (200 ms transition), unless the menu reopened.
      const reduce = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
      if (!reduce) {
        window.setTimeout(() => {
          if (!anchor.hasAttribute("data-message-menu-open")) settle(anchor);
        }, 210);
      } else {
        settle(anchor);
      }
    };
  }, [anchor, own, scrollContainer, syncLayout]);

  // The emoji sheet covers the page, the bubble included.
  useLayoutEffect(() => {
    if (!emojiOpen) return;
    const layer = layerRef.current;
    anchor.hidePopover();
    layer?.hidePopover();
    return () => {
      if (!anchor.isConnected || !anchor.hasAttribute("data-message-menu-open")) return;
      anchor.showPopover();
      if (layer?.isConnected) layer.showPopover();
    };
  }, [anchor, emojiOpen]);

  // Prevent background transcript scrolling while the modal menu is open, without altering overflow or scrollTop. The
  // bubble itself scrolls and lets its text be selected, but only for a touch that starts after the menu opened: the
  // one that opened it would still move the transcript or select a word.
  useEffect(() => {
    const panel = scrollContainer;
    if (!panel) return;
    let fresh = false;
    const begin = (event: Event) => {
      fresh = event.target instanceof Node && anchor.contains(event.target);
      if (fresh) anchor.setAttribute("data-message-selectable", "");
    };
    const prevent = (event: Event) => {
      const inside = event.target instanceof Node && anchor.contains(event.target);
      if (inside && (event.type === "wheel" ? scrolls(anchor) : fresh && (scrolls(anchor) || hasSelection(anchor)))) return;
      if (event.cancelable) event.preventDefault();
    };
    const scroll = () => { if (anchor.scrollTop > 2) setScrolled(true); };
    // Beside a long message the element itself is pressed.
    const click = (event: MouseEvent) => { if (event.target === anchor && scrolls(anchor) && pressedSinceOpen.current) close(); };
    anchor.addEventListener("scroll", scroll, { passive: true });
    anchor.addEventListener("click", click);
    const selected = () => { if (hasSelection(anchor)) onSelectionStart(); };
    document.addEventListener("pointerdown", begin, true);
    document.addEventListener("touchstart", begin, { capture: true, passive: true });
    document.addEventListener("selectionchange", selected);
    panel.addEventListener("wheel", prevent, { passive: false });
    panel.addEventListener("touchmove", prevent, { passive: false });
    return () => {
      panel.removeEventListener("wheel", prevent);
      panel.removeEventListener("touchmove", prevent);
      anchor.removeEventListener("scroll", scroll);
      anchor.removeEventListener("click", click);
      document.removeEventListener("pointerdown", begin, true);
      document.removeEventListener("touchstart", begin, true);
      document.removeEventListener("selectionchange", selected);
    };
  }, [anchor, close, onSelectionStart, scrollContainer]);
  useEffect(() => () => anchor.removeAttribute("data-message-selectable"), [anchor]);

  // Select the actual bubble's text in place when "选择" is chosen; a selection made by a long press stays as it is.
  useLayoutEffect(() => {
    if (!selecting) return;
    if (hasSelection(anchor)) return () => window.getSelection()?.removeAllRanges();
    const textElement = anchor.querySelector<HTMLElement>("[data-message-body]") ?? anchor;
    const selection = window.getSelection();
    if (selection) {
      const range = document.createRange();
      range.selectNodeContents(textElement);
      selection.removeAllRanges();
      selection.addRange(range);
    }
    return () => {
      window.getSelection()?.removeAllRanges();
    };
  }, [anchor, selecting]);

  useEffect(() => {
    if (!selecting && !emojiOpen) {
      menuRef.current?.querySelector<HTMLElement>("[role=menuitem]")?.focus({ preventScroll: true });
    }
    const dismiss = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !emojiOpen) {
        event.preventDefault();
        close();
      }
    };
    document.addEventListener("keydown", dismiss);
    const restore = anchor;
    return () => {
      document.removeEventListener("keydown", dismiss);
      if (restore.isConnected) restore.focus({ preventScroll: true });
    };
  }, [anchor, close, selecting, emojiOpen]);

  async function copyText() {
    if (await copyPlainText(text)) {
      if (alive.current) close();
    } else if (alive.current) {
      setActionError("无法复制。请选择文本后手动复制。");
    }
  }

  async function handOver({ url, name }: { url: string; name: string }) {
    if (submitting.current) return;
    submitting.current = true;
    setPending(true);
    try {
      if (!loaded.current) {
        const answer = await fetch(url, { credentials: "same-origin" });
        if (!answer.ok) throw new Error(String(answer.status));
        loaded.current = await answer.blob();
      }
      await shareFile(loaded.current, name);
      if (alive.current) close();
    } catch (failure) {
      if (alive.current) setActionError(failure instanceof ShareFailure ? failure.message : "分享未完成，请重试。");
    } finally {
      submitting.current = false;
      if (alive.current) setPending(false);
    }
  }

  async function shareText() {
    if (!navigator.share) {
      if (card) return copyText();
      onSelectText();
      return;
    }
    try {
      await navigator.share({ text });
      if (alive.current) close();
    } catch (failure) {
      if (failure instanceof DOMException && failure.name === "AbortError") return;
      setActionError("分享未完成，可以选择文本后手动分享。");
    }
  }

  async function react(emoji: string) {
    if (!onReact || submitting.current) return;
    submitting.current = true;
    setPending(true);
    setReactionFailed(false);
    try {
      await onReact(emoji === selectedReaction ? "" : emoji);
      if (alive.current) close();
    } catch {
      if (alive.current) setReactionFailed(true);
    } finally {
      submitting.current = false;
      if (alive.current) setPending(false);
    }
  }

  // The scrim (black/30 below) reaches the status bar too.
  useCanvasDim("rgb(0 0 0 / 0.3)");

  const bar = onReact && (
    <div
      ref={barRef}
      role="group"
      aria-label="回应"
      aria-busy={pending || undefined}
      style={{ left: placement.barLeft, top: placement.barTop - (placement.scrolls ? currentViewport().top : 0), width: "calc(100vw - 32px)" }}
      className="pointer-events-auto absolute flex h-12 select-none max-w-[calc(100vw-32px)] items-center rounded-full bg-[#fefefe] shadow-[0_4px_16px_#0000001f] dark:bg-[#282828]"
    >
      {/* 48 pt bar, emoji about 27 pt tall with about 10.5 pt above and
          below, 41.5 pt from one emoji to the next, first emoji 18 pt in. Same values as iOS. */}
      <div className="flex h-full min-w-0 items-center gap-[10.5px] overflow-x-auto ps-4 pe-2.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
        {(selectedReaction && !quickReactions.includes(selectedReaction) ? [selectedReaction, ...quickReactions] : quickReactions).map((emoji, index) => (
          <button
            key={emoji}
            type="button"
            disabled={pending}
            aria-label={`${emoji === selectedReaction ? "取消回应" : "回应"} ${emoji}`}
            aria-pressed={emoji === selectedReaction}
            style={{ animationDelay: `${index * 20}ms` }}
            className="relative grid h-full w-[31px] shrink-0 place-items-center text-[27px] leading-none motion-safe:animate-[sprout-pop-in_300ms_cubic-bezier(0.3,1.5,0.5,1)_both]"
            onClick={(event) => { if (deliberate(event)) void react(emoji); }}
          >
            {emoji === selectedReaction && (
              <span aria-hidden="true" className="absolute top-1/2 left-1/2 size-10 -translate-x-1/2 -translate-y-1/2 rounded-full bg-black/16 dark:bg-white/16" />
            )}
            <span className="relative">{emoji}</span>
          </button>
        ))}
      </div>
      <button
        type="button"
        aria-label="更多表情"
        disabled={pending}
        onClick={(event) => { if (deliberate(event)) setEmojiOpen(true); }}
        className="me-[6px] grid size-[34px] shrink-0 place-items-center rounded-full bg-[#ececec] text-[#101010] dark:bg-[#3b3b3b] dark:text-[#f4f4f4]"
      >
        <Glyph name="plus" size={20} />
      </button>
    </div>
  );

  return createPortal(
    <>
      {/* A long message carries the bar along as it scrolls. */}
      {!selecting && placement.scrolls && bar && createPortal(bar, anchor)}
      <button
        type="button"
        aria-label="关闭菜单"
        onClick={(event) => { if (deliberate(event)) close(); }}
        data-testid="message-menu-scrim"
        className="fixed inset-0 z-[42] bg-black/30 motion-safe:animate-[sprout-scrim-in_180ms_ease-out]"
      />
      {!selecting && (
        <div
          ref={layerRef}
          popover="manual"
          data-testid="message-menu"
          role="dialog"
          aria-modal="true"
          aria-label="消息操作"
          className="pointer-events-none fixed inset-0 z-[48] m-0 block size-full max-h-none max-w-none overflow-visible border-0 bg-transparent p-0"
          onKeyDown={(event) => {
            if (emojiOpen || !["Tab", "ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
            const buttons = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>("button:not(:disabled)"));
            if (!buttons.length) return;
            const index = buttons.indexOf(document.activeElement as HTMLButtonElement);
            const direction = event.key === "ArrowUp" || (event.key === "Tab" && event.shiftKey) ? -1 : 1;
            const next = event.key === "Home"
              ? 0
              : event.key === "End"
                ? buttons.length - 1
                : (index + direction + buttons.length) % buttons.length;
            event.preventDefault();
            buttons[next]?.focus();
          }}
        >
          {!placement.scrolls && bar}
          {(reactionFailed || actionError) && (
            <p
              role="alert"
              style={{ left: placement.barLeft, top: Math.max(4, placement.barTop - 30) }}
              className="pointer-events-auto absolute rounded-full bg-white px-3 py-1 text-xs text-[#676c6c] shadow dark:bg-[#262626] dark:text-[#adadad]"
            >
              {actionError || "表态未确认，请重试。"}
            </p>
          )}
          <div
            ref={menuRef}
            role="menu"
            aria-label="消息操作"
            style={{
              left: placement.menuLeft,
              top: placement.menuTop,
              width: defaultMenuWidth,
              maxWidth: "calc(100vw - 16px)",
              transformOrigin: own ? "top right" : "top left",
            }}
            inert={scrolled}
            className={cn("absolute flex flex-col overflow-hidden rounded-[26px] border border-black/8 bg-[#fefefe]/95 py-1.5 shadow-[0_8px_28px_#0000002a] backdrop-blur-xl motion-safe:animate-[sprout-menu-in_320ms_cubic-bezier(0.3,1.25,0.5,1)] dark:border-white/12 dark:bg-[#282828]/95",
              "motion-safe:transition-opacity motion-safe:duration-200", scrolled ? "opacity-0" : "pointer-events-auto")}
          >
            {actions.map(({ id, title, glyph, icon: Icon, destructive, run }) => (
              <button
                key={id}
                type="button"
                role="menuitem"
                data-testid={`message-menu-${id}`}
                className={cn(
                  "flex min-h-11 items-center gap-3 px-4 py-2 text-start text-[17px] leading-[22px] outline-none hover:bg-[#ececec] focus-visible:bg-[#ececec] dark:hover:bg-[#3b3b3b] dark:focus-visible:bg-[#3b3b3b]",
                  destructive ? "text-[#b3263a] dark:text-[#ff5a66]" : "text-[#101010] dark:text-[#f4f4f4]",
                )}
                onClick={(event) => { if (deliberate(event)) run(); }}
              >
                <span aria-hidden="true" className="grid w-6 shrink-0 place-items-center">
                  {glyph ? <Glyph name={glyph} size={22} /> : Icon && <Icon className="size-[19px]" strokeWidth={1.7} />}
                </span>
                {title}
              </button>
            ))}
          </div>
          {emojiOpen && onReact && (
            <Suspense fallback={null}>
              <EmojiPicker
                selected={selectedReaction}
                close={() => setEmojiOpen(false)}
                choose={async (emoji) => {
                  await onReact(emoji === selectedReaction ? "" : emoji);
                  if (alive.current) close();
                }}
              />
            </Suspense>
          )}
        </div>
      )}
    </>,
    document.body,
  );
}

/**
 * Shows the bubble in the browser's top layer, above the header portrait and the tab bar whatever contains the
 * transcript. The element stays where it is in the document, so embedded pages keep running; its row keeps the app.
 */
function raise(anchor: HTMLElement) {
  if (anchor.popover) return;
  const { width } = anchor.getBoundingClientRect();
  keepRow(anchor);
  anchor.popover = "manual";
  Object.assign(anchor.style, { position: "fixed", width: `${width}px`, maxWidth: "none" });
  anchor.showPopover();
}

/** What the message is made of, without the reaction badge and bar placed over it. */
const blocks = (anchor: HTMLElement) => [...anchor.children].filter((child) => getComputedStyle(child).position !== "absolute");

/** The height of the whole message, also while it scrolls. */
function contentHeight(anchor: HTMLElement) {
  const rects = blocks(anchor).map((block) => block.getBoundingClientRect());
  return Math.max(...rects.map((rect) => rect.bottom)) - Math.min(...rects.map((rect) => rect.top));
}

const scrolls = (anchor: HTMLElement) => anchor.hasAttribute("data-message-scroll");

function hasSelection(anchor: HTMLElement) {
  const selection = window.getSelection();
  return Boolean(selection && !selection.isCollapsed && anchor.contains(selection.anchorNode));
}

/**
 * A message taller than the room: the raised element fills the screen and scrolls, with the message where it would
 * otherwise stand. Its blocks move there from the transcript.
 */
function openScroll(anchor: HTMLElement, own: boolean, { cardTop }: MessageMenuPlacement, viewport: MenuViewport, footer: number) {
  const first = !scrolls(anchor);
  const from = first ? restingBox(anchor, own).top : 0;
  if (first) {
    const { left, width } = restingBox(anchor, own);
    anchor.setAttribute("data-message-scroll", "");
    anchor.style.paddingLeft = `${left}px`;
    anchor.style.paddingRight = `${document.documentElement.clientWidth - left - width}px`;
  }
  Object.assign(anchor.style, {
    left: "0", top: `${viewport.top}px`, width: "100%", height: `${viewport.height}px`, transform: "",
    paddingTop: `${cardTop - viewport.top}px`, paddingBottom: `${footer}px`,
  });
  if (first) glide(anchor, from);
}

/** Back to its row as the whole message; the blocks slide home from where they were scrolled to. */
function closeScroll(anchor: HTMLElement, own: boolean) {
  const from = blocksTop(anchor);
  const width = anchor.clientWidth - parseFloat(anchor.style.paddingLeft) - parseFloat(anchor.style.paddingRight);
  anchor.removeAttribute("data-message-scroll");
  for (const property of ["padding", "height"]) anchor.style.removeProperty(property);
  anchor.style.width = `${width}px`;
  followRow(anchor, own);
  glide(anchor, from);
}

const blocksTop = (anchor: HTMLElement) => Math.min(...blocks(anchor).map((block) => block.getBoundingClientRect().top));

function glide(anchor: HTMLElement, from: number) {
  if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
  const shift = from - blocksTop(anchor);
  for (const block of blocks(anchor)) {
    block.animate([{ transform: `translateY(${shift}px)` }, { transform: "none" }], { duration: 200, easing: "cubic-bezier(0.4, 0, 0.2, 1)" });
  }
}

/** The room the message takes in the transcript. */
function keepRow(anchor: HTMLElement) {
  const row = anchor.parentElement;
  if (row) row.style.height = `${contentHeight(anchor) + parseFloat(getComputedStyle(anchor).marginBottom)}px`;
}

/** Where the message stands in the transcript, whether raised or not. The row moves when the keyboard closes. */
function restingBox(anchor: HTMLElement, own: boolean) {
  const row = (anchor.parentElement ?? anchor).getBoundingClientRect();
  const width = scrolls(anchor)
    ? anchor.clientWidth - parseFloat(anchor.style.paddingLeft) - parseFloat(anchor.style.paddingRight)
    : anchor.getBoundingClientRect().width;
  return { left: own ? row.right - width : row.left, top: row.top, width, height: contentHeight(anchor) };
}

function followRow(anchor: HTMLElement, own: boolean) {
  keepRow(anchor);
  const { left, top } = restingBox(anchor, own);
  anchor.style.left = `${left}px`;
  anchor.style.top = `${top}px`;
}

function lower(anchor: HTMLElement) {
  if (!anchor.popover) return;
  if (anchor.isConnected) anchor.hidePopover();
  anchor.popover = null;
  for (const property of ["position", "width", "max-width", "height", "padding", "left", "top"]) anchor.style.removeProperty(property);
  anchor.parentElement?.style.removeProperty("height");
}

function settle(anchor: HTMLElement) {
  lower(anchor);
  anchor.removeAttribute("data-message-lifted");
}

/** The first delete explains what deleting does, like iOS; later deletes go through directly. */
export function DeleteExplanation({ confirm, cancel }: { confirm: () => void; cancel: () => void }) {
  return <AlertCard title="删除消息" message="删除后，这条消息会从对话中移除，助理之后也不会再看到它。" close={cancel}
    action={{ label: "删除", danger: true }} submit={confirm} />;
}

export function deleteExplained() {
  try { return localStorage.getItem(deleteExplainedKey) === "1"; } catch { return false; }
}

export function rememberDeleteExplained() {
  try { localStorage.setItem(deleteExplainedKey, "1"); } catch { /* Explain again next time. */ }
}
