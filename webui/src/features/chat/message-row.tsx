import { ContextMenu, DropdownMenu } from "radix-ui";
import { SmilePlus, Star, StarOff } from "@/components/ui/icons";
import { memo, useCallback, useEffect, useRef, useState } from "react";
import type { MouseEvent as ReactMouseEvent, PointerEvent as ReactPointerEvent } from "react";
import { api } from "@/client/api";
import type { Artifact, Message, MessageCard, MessageQuote } from "@/client/api";
import { formatDate } from "@/client/format";
import { Button } from "@/components/ui/button";
import { desktopMenuDanger, desktopMenuPanel, desktopMenuRow } from "@/components/ui/desktop-menu";
import { Glyph } from "@/components/ui/glyph";
import { BrowserReferenceCard } from "@/features/browser/browser-reference-card";
import { useBrowserDark } from "@/lib/browser-theme";
import { bubbleSurface } from "@/features/identity/bubble-colors";
import type { ResolvedBubbleColors } from "@/features/identity/portrait";
import { tapHaptic } from "@/lib/haptics";
import { cn } from "@/lib/utils";
import { AudioBar } from "@/features/library/audio-bar";
import { AlarmCard } from "./alarm-card";
import { AvatarShareCard } from "./avatar-share";
import { assistantBubbleColor } from "./bubble";
import { WidgetCard } from "./chat-widget";
import { SentMedia } from "./composer-attachment-tray";
import { copyPlainText } from "./copy-text";
import { AttachmentButton, QuickReplies, ReferenceCard, AppCard } from "./message-cards";
import type { MessageLayout } from "./message-layout";
import { hasReveal, LiveReplyText } from "./live-reply";
import { MessageMarkdown } from "./message-markdown";
import { inlineActions } from "./message-menu-layout";
import { MessageMenu } from "./message-menu";
import { MessageReactionPicker, MoreReactions, quickReactions } from "./message-reaction";
import { PictureChoices } from "./picture-choices";
import { StickerMessage } from "@/features/stickers/sticker-message";
import { useStickers } from "@/features/stickers/stickers";
import { useReactionBurst } from "./reaction-burst";
import { SkinChangeCard } from "./skin-change-card";
import { userBubbleWidth, UserReferences } from "./user-references";
import { term, useSkinTheme } from "@/lib/skin-theme";
import { cardSummary } from "./widget";

/** Bubbles leave 18 to 20 % of the message list beside them: enough for 更多 with two more buttons, or with one. */
const roomForTwo = "hidden @min-[520px]/messages:contents";
const roomForOne = "hidden @min-[400px]/messages:contents";

/** What a finger holds or drags for itself. Buttons are not: holding a picture opens the menu, and the click after it is dropped. */
const ownTouch = "a,input,select,textarea,[contenteditable]";

type ReplySwipe = { pointerId: number; x: number; y: number; dragging: boolean };

const reactionBadgeClass = "absolute end-1.5 -bottom-3.5 inline-flex h-[26px] min-w-[27px] items-center justify-center rounded-full border-2 border-[#fcfcfc] bg-secondary px-[3px] text-sm leading-none max-md:border-[#f8f8f8] dark:border-[#171717]";

/** Assistant messages leave this much of the line free. */
export function assistantBubbleWidth(mobile: boolean) {
  return mobile ? "max-w-[calc(100%-21px)]" : "max-w-[min(80%,612px)]";
}

export const MessageRow = memo(function MessageRow({
  message,
  onReact: react,
  onReply: replyTo,
  onDelete: remove,
  onChoose: choose,
  pickedPicture,
  onPickPicture: pick,
  onFavorite,
  onAddSticker,
  workingPicture,
  avatarRevision,
  mobile,
  assistant,
  userColors,
  layout,
  scrollContainer,
  onMenuOpenChange,
  onDismissKeyboard,
  sessionID,
  onOpenAttachment,
  onOpenApp,
  onOpenReference,
  onOpenConnectorSettings,
  keepComposerFocus,
  browserDetailID,
  replyHighlighted,
  searchHighlighted,
  revealKey,
}: {
  message: Message;
  // Handlers take the message, so every row shares them.
  onReact?: (message: Message, emoji: string) => Promise<void>;
  onReply?: (message: Message, card?: MessageCard) => void;
  onDelete?: (message: Message) => void;
  onChoose?: (message: Message, id: string) => Promise<void>;
  pickedPicture?: string;
  onPickPicture?: (message: Message, item: Artifact) => void;
  onFavorite: (id: string, favorite: boolean) => void;
  onAddSticker: (item: Artifact) => void;
  workingPicture?: string;
  avatarRevision?: number;
  mobile: boolean;
  assistant: string;
  userColors: ResolvedBubbleColors;
  layout: MessageLayout;
  scrollContainer?: HTMLElement | null;
  onMenuOpenChange: (messageID: string, open: boolean) => void;
  onDismissKeyboard: () => void;
  sessionID?: string;
  onOpenAttachment: (id: string) => void;
  /** `card` is the card the app opens from. */
  onOpenApp?: (id: string, card?: HTMLElement) => void;
  onOpenReference: (reference: MessageQuote) => void;
  onOpenConnectorSettings?: (id?: string) => void;
  keepComposerFocus: (event: ReactMouseEvent) => void;
  browserDetailID?: string;
  replyHighlighted: boolean;
  searchHighlighted: boolean;
  /** The row this reply came in as, when it is still here. */
  revealKey?: string;
}) {
  const onReact = react && ((emoji: string) => react(message, emoji));
  const onReply = replyTo && ((card?: MessageCard) => replyTo(message, card));
  const onDelete = remove && (() => remove(message));
  const onChoose = choose && ((id: string) => choose(message, id));
  const onPickPicture = pick && ((item: Artifact) => pick(message, item));
  const own = message.role === "user";
  const userReaction = message.reactions?.find(({ actor }) => actor === "user")?.emoji;
  const reactionBadge = !message.deleted && (own
    ? message.reactions?.find(({ actor }) => actor === "assistant")?.emoji : userReaction);
  const badge = useReactionBurst<HTMLSpanElement>(message.id, own && reactionBadge ? reactionBadge : undefined);
  const { blocks, quotes, plainText } = layout;
  const dark = useBrowserDark();
  useSkinTheme(); // Drawn again when the skin renames the parts of the app.
  const fill = own ? { backgroundColor: userColors.background, color: userColors.foreground }
    : { backgroundColor: assistantBubbleColor(mobile, dark) };
  // Swiping a message that is one page, or answering it with the button beside it, quotes the page.
  const onlyPage = blocks.length === 1 && (blocks[0].kind === "widget" || blocks[0].kind === "sticker") ? blocks[0].reference : undefined;
  const stickers = blocks.flatMap((block) => block.kind === "sticker" ? [block.reference] : []);
  const pictures = message.attachments?.filter((item) => item.status === "ready" && item.mediaType.startsWith("image/") && item.localPreview === undefined) ?? [];
  const addSticker = !message.deleted && pictures.length === 1 ? () => onAddSticker(pictures[0]) : undefined;
  // A message that is one file or one card has no text to copy or select.
  const onlyFile = blocks.length === 1 && blocks[0].kind === "attachment" && blocks[0].item.status === "ready" ? blocks[0].item : undefined;
  const onlyCard = blocks.every(({ kind }) => kind !== "text" && kind !== "replies");
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState(false);
  const [reactionError, setReactionError] = useState(false);
  const [allReactions, setAllReactions] = useState(false);
  const actionBar = useRef<HTMLDivElement>(null);
  const [inline, setInline] = useState<ReturnType<typeof inlineActions>>();
  const menuLeads = useRef(false);
  const swipe = useRef<ReplySwipe>(undefined);
  const swipeIcon = useRef<SVGSVGElement>(null);
  const canSwipe = mobile && Boolean(onReply);
  const longPress = useRef<{ pointerId: number; x: number; y: number; timer: number }>(undefined);
  const suppressClick = useRef(0);
  // The menu opened during this touch; its release must not reach the bubble as a click.
  const pressHeld = useRef(false);
  const [menuAnchor, setMenuAnchor] = useState<HTMLElement>();
  /** The page the menu is about; without it the menu is about the whole message. */
  const [menuPage, setMenuPage] = useState<MessageCard>();
  const first = blocks[0];
  const menuCard = menuPage ?? (onlyCard && first && "reference" in first ? first.reference : undefined);
  const [selecting, setSelecting] = useState(false);
  const body = { "data-message-body": "", testID: selecting ? "message-select-text" : undefined,
    className: selecting ? "select-text [-webkit-user-select:text]" : undefined };
  const canMenu = mobile && !message.deleted;

  useEffect(() => {
    onMenuOpenChange(message.id, Boolean(menuAnchor));
    return () => onMenuOpenChange(message.id, false);
  }, [menuAnchor, message.id, onMenuOpenChange]);

  /**
   * R5-UI-08 / R6-BUG-01: the menu opens the moment a touch has been held for the threshold, without waiting
   * for the finger to lift, and elevates the actual bubble in place without cloning or hiding it.
   */
  function openMenu(bubble: HTMLElement, pressed = false, page?: MessageCard) {
    if (menuAnchor || performance.now() < suppressClick.current) return;
    if (pressed) {
      tapHaptic();
      pressHeld.current = true;
    }
    cancelLongPress();
    if (swipe.current) {
      bubble.removeAttribute("data-reply-dragging");
      bubble.style.removeProperty("transform");
      swipe.current = undefined;
    }
    onDismissKeyboard();
    suppressClick.current = performance.now() + 500;
    setSelecting(false);
    setMenuPage(page);
    setMenuAnchor(bubble);
  }

  /** A held sticker has a menu of its own; anything else opens the message's. */
  function hold(bubble: HTMLElement, target: EventTarget, pressed = false) {
    const element = (target instanceof Element ? target.closest<HTMLElement>("[data-sticker]") : undefined)
      ?? (onlyPage?.kind === "sticker" ? bubble.querySelector<HTMLElement>("[data-sticker]") : undefined);
    const sticker = element && stickers.find(({ id }) => id === element.dataset.sticker);
    if (element && sticker) openMenu(element, pressed, sticker);
    else openMenu(bubble, pressed);
  }

  const startSelecting = useCallback(() => setSelecting(true), []);

  function closeMenu() {
    setSelecting(false);
    setMenuAnchor(undefined);
  }

  function cancelLongPress() {
    if (!longPress.current) return;
    window.clearTimeout(longPress.current.timer);
    longPress.current = undefined;
  }

  function beginPress(event: ReactPointerEvent<HTMLDivElement>) {
    if (menuAnchor) return;
    if (canMenu && event.pointerType === "touch" && event.isPrimary
        && !(event.target instanceof Element && event.target.closest(ownTouch))) {
      cancelLongPress();
      const bubble = event.currentTarget, { target } = event;
      // About half a second, like the system long press.
      pressHeld.current = false;
      longPress.current = { pointerId: event.pointerId, x: event.clientX, y: event.clientY, timer: window.setTimeout(() => hold(bubble, target, true), 500) };
    }
    if (canSwipe) beginSwipe(event);
  }

  function movePress(event: ReactPointerEvent<HTMLDivElement>) {
    if (selecting) return;
    const press = longPress.current;
    if (press?.pointerId === event.pointerId && Math.hypot(event.clientX - press.x, event.clientY - press.y) > 10) cancelLongPress();
    if (canSwipe && !menuAnchor) moveSwipe(event);
  }

  function endPress(event: ReactPointerEvent<HTMLDivElement>) {
    if (longPress.current?.pointerId === event.pointerId) cancelLongPress();
    if (pressHeld.current) {
      pressHeld.current = false;
      suppressClick.current = performance.now() + 400;
    }
    if (canSwipe && !menuAnchor) finishSwipe(event);
  }

  function beginSwipe(event: ReactPointerEvent<HTMLDivElement>) {
    const bubble = event.currentTarget;
    bubble.removeAttribute("data-reply-swipe-complete");
    if (event.pointerType !== "touch" || !event.isPrimary || event.clientX < 25 ||
        (event.target instanceof Element && event.target.closest(ownTouch))) return;
    swipe.current = { pointerId: event.pointerId, x: event.clientX, y: event.clientY, dragging: false };
    if (swipeIcon.current) {
      swipeIcon.current.style.left = `${bubble.offsetLeft + 4}px`;
      swipeIcon.current.style.top = `${(bubble.parentElement?.offsetTop ?? 0) + bubble.offsetTop + (bubble.offsetHeight - 16) / 2}px`;
    }
  }

  function moveSwipe(event: ReactPointerEvent<HTMLDivElement>) {
    const touch = swipe.current;
    if (!touch || event.pointerId !== touch.pointerId) return;
    const dx = event.clientX - touch.x;
    const dy = Math.abs(event.clientY - touch.y);
    if (!touch.dragging) {
      if (dx >= 16 && dx > dy * 1.3) {
        touch.dragging = true;
        event.currentTarget.setAttribute("data-reply-dragging", "");
      } else {
        if (dy >= 16 || dx <= -16) swipe.current = undefined;
        return;
      }
    }
    const offset = dx > dy * 1.3 ? Math.min(60, dx * 0.7) : 0;
    event.currentTarget.style.transform = `translateX(${offset}px)`;
    if (swipeIcon.current) swipeIcon.current.style.opacity = String(Math.min(1, offset / 40));
  }

  function finishSwipe(event: ReactPointerEvent<HTMLDivElement>) {
    const touch = swipe.current;
    if (!touch || event.pointerId !== touch.pointerId) return;
    swipe.current = undefined;
    if (!touch.dragging) return;
    const bubble = event.currentTarget;
    bubble.removeAttribute("data-reply-dragging");
    bubble.style.removeProperty("transform");
    if (swipeIcon.current) swipeIcon.current.style.removeProperty("opacity");
    if (event.type !== "pointerup") return;
    bubble.setAttribute("data-reply-swipe-complete", "");
    const dx = event.clientX - touch.x;
    if (dx >= 52 && dx > Math.abs(event.clientY - touch.y) * 1.3) onReply?.(onlyPage);
  }

  const copyValue = onlyCard && menuCard?.kind === "app" ? menuCard.title : plainText;
  async function copy() {
    const done = await copyPlainText(copyValue);
    setCopied(done);
    setCopyError(!done);
  }

  // Desktop hover actions beside the bubble, centred on it: your messages show 更多 · 复制 · 回复
  // on the left, the assistant's show 表态 · 回复 · 更多 on the right. Only a right click always lists all actions.
  const actionButton = "size-7 rounded-full text-muted-foreground hover:bg-accent hover:text-foreground";
  const copyButton = onlyPage?.kind !== "sticker" && copyValue.trim() && (
    <Button type="button" variant="quiet" size="icon" className={actionButton} aria-label="复制消息" title={copied ? "已复制" : "复制"} onClick={() => void copy()}>
      <Glyph name="copy" size={18} />
    </Button>
  );
  const replyButton = onReply && (
    <Button type="button" variant="quiet" size="icon" className={actionButton} aria-label="回复" title="回复" data-reply-to-message onClick={() => onReply(onlyPage)}>
      <Glyph name="reply" size={18} />
    </Button>
  );
  const menuItems = (menu: MenuParts, omit?: typeof inline) => <DesktopMessageItems menu={menu} time={message.createdAt} reaction={userReaction}
    react={omit?.react ? undefined : onReact && ((emoji) => void onReact(emoji).then(() => setReactionError(false), () => setReactionError(true)))} moreReactions={() => setAllReactions(true)}
    reply={omit?.reply ? undefined : onReply && (() => { menuLeads.current = true; onReply(onlyPage); })} copy={!omit?.copy && onlyPage?.kind !== "sticker" && copyValue.trim() ? () => void copy() : undefined}
    stickers={stickers} onFavorite={onFavorite} addSticker={addSticker} remove={onDelete && (() => { menuLeads.current = true; onDelete(); })} />;
  /** After 回复 and 删除 the focus belongs to the composer or the dialog. */
  const returnMenuFocus = (event: Event) => {
    if (menuLeads.current) event.preventDefault();
    menuLeads.current = false;
  };
  const moreMenu = (
    <DropdownMenu.Root modal={false} onOpenChange={(open) => { if (open) setInline(inlineActions(actionBar.current)); }}>
      <DropdownMenu.Trigger asChild>
        <Button type="button" variant="quiet" size="icon" className={cn(actionButton, "data-[state=open]:bg-accent")} aria-label="更多选项" title="更多选项">
          <Glyph name="more" size={18} />
        </Button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content side="bottom" align={own ? "start" : "end"} sideOffset={4} collisionPadding={8} aria-label="消息操作" className={desktopMenuPanel}
          onCloseAutoFocus={returnMenuFocus}>{menuItems(DropdownMenu, inline)}</DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
  const desktopActions = !mobile && (
    <div className="relative w-0 shrink-0 self-center">
      <div ref={actionBar} data-testid="message-actions" onMouseDown={(event) => { if (event.button === 0) event.preventDefault(); }}
        className={cn("pointer-events-none absolute top-1/2 z-10 flex -translate-y-1/2 items-center gap-0 opacity-0 motion-safe:transition-opacity motion-safe:duration-100",
          "group-hover:pointer-events-auto group-hover:opacity-100 group-focus-within:pointer-events-auto group-focus-within:opacity-100 has-[[data-state=open]]:pointer-events-auto has-[[data-state=open]]:opacity-100",
          own ? "end-1.5" : "start-1.5")}>
        {/* What the width of the message list leaves room for: both actions, only 回复, or only 更多, which has them all. */}
        {own
          ? <>{moreMenu}<span data-inline-action="copy" className={roomForTwo}>{copyButton}</span><span data-inline-action="reply" className={roomForOne}>{replyButton}</span></>
          : <>{onReact && <span data-inline-action="react" className={roomForTwo}><MessageReactionPicker key={sessionID} selected={userReaction} onReact={onReact} /></span>}<span data-inline-action="reply" className={roomForOne}>{replyButton}</span>{moreMenu}</>}
      </div>
    </div>
  );

  const halo = replyHighlighted && "shadow-[0_0_12px_3px_rgba(79,146,226,0.38)] dark:shadow-[0_0_12px_3px_rgba(90,162,245,0.45)]";
  if (message.deleted) {
    // Same placeholder as iOS. A deleted message keeps its place but offers no actions.
    return (
      <article id={`message-${message.id}`} tabIndex={-1} data-testid={`message-deleted-${message.id}`} data-reply-highlighted={replyHighlighted || undefined} data-search-highlighted={searchHighlighted || undefined}
        aria-label={own ? "你" : assistant}
        className="flex scroll-m-32 flex-col items-end rounded-2xl focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-ring motion-safe:transition-[background-color,box-shadow] motion-safe:duration-200 dark:focus-visible:outline-sky-400">
        <p className={cn("rounded-full border border-border px-3.5 py-2 text-sm leading-4 text-muted-foreground", halo)}>消息已删除</p>
      </article>
    );
  }

  const bubble = (
    <div
      tabIndex={mobile ? 0 : undefined}
      onContextMenuCapture={mobile ? undefined : keepSystemMenu}
      data-reply-swipe-surface={canSwipe || undefined}
      data-message-menu-open={menuAnchor && !menuPage ? "" : undefined}
      onPointerDown={canSwipe || canMenu ? beginPress : undefined}
      onPointerMove={canSwipe || canMenu ? movePress : undefined}
      onPointerUp={canSwipe || canMenu ? endPress : undefined}
      onPointerCancel={canSwipe || canMenu ? endPress : undefined}
      onLostPointerCapture={canSwipe || canMenu ? endPress : undefined}
      onContextMenu={canMenu ? (event) => {
        // With the menu open, a long press selects text (Android asks here first).
        if (menuAnchor) return;
        event.preventDefault();
        hold(event.currentTarget, event.target);
      } : undefined}
      onKeyDown={canMenu ? (event) => {
        if (event.key === "ContextMenu" || (event.shiftKey && event.key === "F10")) {
          event.preventDefault();
          hold(event.currentTarget, event.target);
        }
      } : undefined}
      onClickCapture={canSwipe || canMenu ? (event) => {
        if (performance.now() < suppressClick.current) {
          event.preventDefault();
          event.stopPropagation();
          return;
        }
        if (!event.currentTarget.hasAttribute("data-reply-swipe-complete")) return;
        event.currentTarget.removeAttribute("data-reply-swipe-complete");
        event.preventDefault();
        event.stopPropagation();
      } : undefined}
      className={cn(
        "relative flex min-w-0 flex-col gap-1.5 text-lg [&>*+[data-card]]:mt-1.5 [&>[data-card]+*:not([data-card])]:mt-1.5",
        own ? "items-end" : "items-start",
        // As wide as its content, so the actions beside it start at the card. Cards name their own width.
        "w-fit",
        reactionBadge && "mb-4",
        "motion-safe:transition-[transform,filter,box-shadow] motion-safe:duration-200",
        canSwipe && "touch-pan-y touch-pinch-zoom data-[reply-dragging]:transition-none",
        canMenu && !selecting && "[-webkit-touch-callout:none] select-none",
        selecting && "select-text [-webkit-user-select:text] [-webkit-touch-callout:default] cursor-text",
        // The menu shows only the bubble in the top layer; the rest of its row stays dimmed.
        "data-[message-menu-open]:brightness-[1.04]",
        // Phone widths follow the measured gaps: about 76 px clear beside a user bubble and 37 px beside an
        // assistant bubble, counting the 16 px page inset.
        own
          ? userBubbleWidth(mobile)
          : assistantBubbleWidth(mobile),
        halo && "rounded-2xl", halo,
      )}
    >
      {blocks.map((block, index) => {
        const { outer } = block.corners;
        switch (block.kind) {
          case "text":
            return <div key={index} style={{ ...(own ? bubbleSurface(userColors, outer) : fill), borderRadius: outer }}
              className="w-fit max-w-full min-h-11 min-w-0 px-[15px] py-[11px] whitespace-pre-wrap wrap-anywhere">
              {own ? <span data-message-body="" data-testid={selecting ? "message-select-text" : undefined}
                className={selecting ? "select-text [-webkit-user-select:text]" : undefined}>{block.text}</span>
                : revealKey && hasReveal(revealKey) && blocks.filter(({ kind }) => kind === "text").length === 1
                  ? <LiveReplyText rowKey={revealKey} text={block.text} {...body} /> : <MessageMarkdown text={block.text} {...body} />}
            </div>;
          case "widget":
            return <WidgetCard key={sessionID + ":" + block.reference.id} reference={block.reference}
              sessionID={sessionID!} mobile={mobile} radius={outer} menuOpen={Boolean(menuAnchor && menuPage?.id === block.reference.id)}
              onHold={canMenu ? (card) => { tapHaptic(); openMenu(card, false, block.reference); } : undefined} />;
          case "sticker":
            return <StickerMessage key={"sticker:" + block.reference.id} reference={block.reference} menuOpen={Boolean(menuAnchor && menuPage?.id === block.reference.id)} />;
          case "app":
            return <ul key={"app:" + block.reference.id} data-card="" aria-label={`${term.app}卡片`} className="w-[612px] max-w-full min-w-0">
              <AppCard reference={block.reference} sessionID={sessionID} corners={block.corners} open={(card) => onOpenApp!(block.reference.id, card)} />
            </ul>;
          case "browser":
            return <ul key={"browser:" + block.reference.id} data-card="" aria-label="浏览器卡片" className="w-[min(87vw,440px)] max-w-full min-w-0">
              <BrowserReferenceCard key={sessionID} sessionID={sessionID!} id={block.reference.id} title={block.reference.title}
                radius={outer} summary={block.reference.summary} detailOpen={browserDetailID === block.reference.id}
                open={() => onOpenReference(block.reference)} />
            </ul>;
          case "reference": {
            const { reference } = block;
            if (reference.kind === "avatar_share") return sessionID && <ul key={"avatar:" + reference.id} data-card="" aria-label="新头像" className="max-w-full min-w-0">
              <AvatarShareCard reference={reference} sessionID={sessionID} mobile={mobile} radius={outer} fill={fill.backgroundColor}
                working={workingPicture} revision={avatarRevision} open={onOpenAttachment} keepComposerFocus={keepComposerFocus} />
            </ul>;
            if (reference.kind === "skin") return <ul key={"skin:" + reference.id} data-card="" aria-label="皮肤" className="max-w-full min-w-0">
              <SkinChangeCard reference={reference} radius={outer} fill={fill.backgroundColor} />
            </ul>;
            if (reference.kind === "alarm") return <ul key={"alarm:" + reference.id} aria-label="闹钟" className="max-w-full min-w-0">
              <AlarmCard reference={reference} radius={outer} fill={fill.backgroundColor} />
            </ul>;
            // A connector or model card carries the reply's own fill and joins the text above it, like the alarm.
            const joined = reference.kind === "connector_connect" || reference.kind === "model_setup";
            return <ul key={JSON.stringify([reference.kind, "sessionId" in reference && reference.sessionId, reference.id])} data-card={joined ? undefined : ""} aria-label="消息引用" className="max-w-full min-w-0">
              <ReferenceCard reference={reference} sessionID={sessionID} assistant={assistant} radius={outer} fill={fill.backgroundColor} onOpenApp={onOpenApp}
                onOpen={sessionID ? onOpenReference : undefined}
                onOpenConnectorSettings={message.role === "assistant" ? onOpenConnectorSettings : undefined}
                keepComposerFocus={keepComposerFocus} />
            </ul>;
          }
          case "choices":
            return <PictureChoices key="choices" items={block.items} sessionID={sessionID!} radius={outer} fill={fill.backgroundColor}
              picked={pickedPicture} pick={onPickPicture} open={onOpenAttachment} keepComposerFocus={keepComposerFocus} />;
          case "attachment":
            return <ul key={"file:" + block.item.id} data-card={block.card ? "" : undefined} className="max-w-full min-w-0" aria-label="消息附件">
              <li>{block.card
                ? <AttachmentButton item={block.item} mobile={mobile} radius={outer} fill={own ? undefined : fill.backgroundColor} onOpen={() => onOpenAttachment(block.item.id)} />
                : block.item.mediaType.startsWith("audio/") ? <AudioBar item={block.item} sessionID={sessionID!} radius={outer} fill={fill.backgroundColor} messageID={message.id} />
                : <SentMedia item={block.item} sessionID={sessionID!} radius={outer} onOpen={() => onOpenAttachment(block.item.id)} />}</li>
            </ul>;
          case "replies":
            return <div key="replies" style={{ ...fill, borderRadius: outer }} className={cn("w-full max-w-full min-w-0 px-[15px] py-[11px]", !mobile && "min-w-[min(100%,340px)]")}>
              <QuickReplies replies={block.replies} choose={onChoose} mobile={mobile} />
            </div>;
        }
      })}
      {/* iOS: 6 px in from the bubble's right edge and 14 px below it, on every bubble; hidden while the menu is open. */}
      {reactionBadge && (own || !onReact
        ? <span ref={badge} role="img" aria-label={`${own ? assistant : "你"}的回应 ${reactionBadge}`} data-testid="message-reaction-badge"
          className={cn("pointer-events-none", reactionBadgeClass, menuAnchor && "hidden")}><span className="inline-block">{reactionBadge}</span></span>
        : <button type="button" aria-label={`取消回应 ${reactionBadge}`} title="取消回应" data-testid="message-reaction-badge"
          onClick={() => void onReact("").catch(() => undefined)}
          className={cn("after:absolute after:-inset-2.5", reactionBadgeClass, menuAnchor && "hidden")}>{reactionBadge}</button>)}
    </div>
  );

  return (
    <article
      id={`message-${message.id}`}
      tabIndex={-1}
      data-reply-highlighted={replyHighlighted || undefined}
      data-search-highlighted={searchHighlighted || undefined}
      className={cn(
        "group relative flex scroll-m-32 flex-col rounded-2xl focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-ring motion-safe:transition-[background-color,box-shadow] motion-safe:duration-200 dark:focus-visible:outline-sky-400",
        own ? "items-end" : "items-start",
      )}
      aria-label={own ? "你" : assistant}
    >
      {quotes.length > 0 && (
        <UserReferences references={quotes} assistant={assistant} mobile={mobile} sessionID={sessionID} apart={blocks[0]?.kind === "sticker"}
          onOpenApp={onOpenApp} onOpen={sessionID ? onOpenReference : undefined} keepComposerFocus={keepComposerFocus} />
      )}
      {canSwipe && <Glyph name="reply" size={20} ref={swipeIcon}
        className="pointer-events-none absolute z-10 text-muted-foreground opacity-0" />}
      <div className={cn("relative flex w-full min-w-0 items-center", own ? "justify-end" : "justify-start")}>
        {own && desktopActions}
        {mobile ? bubble : <ContextMenu.Root modal={false}>
          <ContextMenu.Trigger asChild>{bubble}</ContextMenu.Trigger>
          <ContextMenu.Portal>
            <ContextMenu.Content aria-label="消息操作" collisionPadding={8} className={desktopMenuPanel} onCloseAutoFocus={returnMenuFocus}>{menuItems(ContextMenu)}</ContextMenu.Content>
          </ContextMenu.Portal>
        </ContextMenu.Root>}
        {!own && desktopActions}
      </div>
      {menuAnchor && (
        <MessageMenu
          anchor={menuAnchor}
          scrollContainer={scrollContainer}
          own={own}
          text={menuCard ? [menuCard.title, cardSummary(menuCard)].filter((line, index, lines) => line && lines.indexOf(line) === index).join("\n") : plainText}
          card={Boolean(menuPage) || onlyCard}
          copyTitle={menuCard?.kind === "app" ? menuCard.title : undefined}
          file={sessionID ? onlyFile && { url: api.artifactURL(sessionID, onlyFile.id), name: onlyFile.name } : undefined}
          sticker={menuPage?.kind === "sticker" ? menuPage.id : undefined}
          onFavorite={onFavorite}
          onAddSticker={addSticker}
          selecting={selecting}
          onSelectText={startSelecting}
          onSelectionStart={startSelecting}
          selectedReaction={userReaction}
          onReact={onReact}
          onReply={onReply && (() => onReply(menuPage ?? onlyPage))}
          onDelete={onDelete}
          close={closeMenu}
        />
      )}
      <span role="status" className={copyError || reactionError ? "mt-1 text-xs leading-4 text-muted-foreground" : "sr-only"}>
        {copyError ? "当前浏览器无法访问剪贴板。可以按住消息手动复制。" : reactionError ? "表态未确认，请重试。" : copied ? "已复制" : ""}
      </span>
      {allReactions && onReact && <MoreReactions selected={userReaction} onReact={onReact} close={() => setAllReactions(false)} />}
    </article>
  );
});

/** On selected text and links a right click keeps the browser's own menu, which copies the selection or the address. */
function keepSystemMenu(event: ReactMouseEvent<HTMLElement>) {
  const selection = window.getSelection();
  if (event.target instanceof Element && event.target.closest("a, input, textarea")
    || selection && !selection.isCollapsed && selection.containsNode(event.currentTarget, true)) event.stopPropagation();
}

/** Both Radix menus, the “…” button's and the right click's, draw the same items. */
type MenuParts = Pick<typeof DropdownMenu, "Item" | "Label">;

function DesktopMessageItems({ menu, time, reaction, react, moreReactions, reply, copy, stickers, onFavorite, addSticker, remove }: {
  menu: MenuParts; time?: string; reaction?: string; react?: (emoji: string) => void; moreReactions: () => void; reply?: () => void; copy?: () => void;
  stickers: MessageCard[]; onFavorite: (id: string, favorite: boolean) => void; addSticker?: () => void; remove?: () => void;
}) {
  const { Item, Label } = menu;
  const first = quickReactions.slice(0, 6);
  const emoji = "grid size-9 cursor-default place-items-center rounded-full text-xl leading-none outline-none data-highlighted:bg-accent";
  return <>
    {react && <div role="group" aria-label="消息表态" className="mb-1 flex border-b border-border pb-1">
      {(reaction && !first.includes(reaction) ? [...first.slice(0, 5), reaction] : first).map((value) => <Item key={value} aria-label={`${value === reaction ? "取消回应" : "回应"} ${value}`}
        className={cn(emoji, value === reaction && "bg-black/8 dark:bg-white/14")} onSelect={() => react(value === reaction ? "" : value)}>{value}</Item>)}
      <Item aria-label="更多表情" className={emoji} onSelect={moreReactions}><Glyph name="plus" size={18} /></Item>
    </div>}
    {time && <Label className="px-2.5 pt-1 pb-1.5 text-xs text-muted-foreground">{formatDate(time)}</Label>}
    {reply && <Item className={desktopMenuRow} data-reply-to-message="" onSelect={reply}><Glyph name="reply" size={18} />回复</Item>}
    {copy && <Item className={desktopMenuRow} onSelect={copy}><Glyph name="copy" size={18} />复制</Item>}
    {stickers.map(({ id }) => <FavoriteItem key={id} id={id} item={Item} change={onFavorite} />)}
    {addSticker && <Item className={desktopMenuRow} onSelect={addSticker}><SmilePlus aria-hidden="true" className="size-[18px]" strokeWidth={1.7} />添加为表情包</Item>}
    {remove && <Item className={cn(desktopMenuRow, desktopMenuDanger)} onSelect={remove}><Glyph name="trash" size={18} />删除</Item>}
  </>;
}

function FavoriteItem({ id, item: Item, change }: { id: string; item: MenuParts["Item"]; change: (id: string, favorite: boolean) => void }) {
  const sticker = useStickers().stickers?.find((item) => item.id === id);
  if (!sticker) return null;
  const Icon = sticker.favorite ? StarOff : Star;
  return <Item className={desktopMenuRow} onSelect={() => change(id, !sticker.favorite)}>
    <Icon aria-hidden="true" className="size-[18px]" strokeWidth={1.7} />{sticker.favorite ? "取消收藏" : "收藏表情包"}
  </Item>;
}
