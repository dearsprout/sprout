import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { CSSProperties, FormEvent, MouseEvent as ReactMouseEvent, ReactNode, RefObject } from "react";
import { api } from "@/client/api";
import type { Session } from "@/client/api";
import { StickerGrid, StickerPopover } from "@/features/stickers/sticker-panel";
import type { SentSticker } from "@/features/stickers/stickers";
import { Button } from "@/components/ui/button";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { glassField, glassPress, glassSurface } from "@/components/ui/glass";
import { Glyph } from "@/components/ui/glyph";
import { Textarea } from "@/components/ui/textarea";
import type { ResolvedBubbleColors } from "@/features/identity/portrait";
import type { useDictation } from "@/features/voice/dictation";
import { DictationBar, DictationSpinner } from "@/features/voice/dictation-bar";
import { recheckDictation } from "@/features/voice/dictation-support";
import { needsHTTPS } from "@/features/voice/https-help";
import { ModelSetupSheet } from "@/features/onboarding/model-setup";
import { nativeSurface } from "@/lib/native-shell";
import { cn } from "@/lib/utils";
import { ComposerAttachmentTray } from "./composer-attachment-tray";
import { QuickFiles } from "./quick-files";
import type { useDraft } from "./use-draft";
import { term } from "@/lib/skin-theme";

/** The Mac client's quick chat: a card with the text above the buttons, attachments straight into the tray. */
const quick = nativeSurface === "quick";

/** The floating composer with the notices and the jump button above it. */
export function Composer({ composer, dock, session, sideChat, mobile, historical, assistant, userColors, notices, showJumpToLatest, returnToLatest,
  canSend, showStop, stopping, paused, voiceCallActive, send, canSendSticker, sendSticker, notify, stop, onAttach, onFocusChange, onStickersChange, keepComposerFocus }: {
  composer: ReturnType<typeof useDraft>;
  dock: RefObject<HTMLDivElement | null>;
  session?: Session;
  sideChat: boolean;
  mobile: boolean;
  historical: boolean;
  assistant: string;
  userColors: ResolvedBubbleColors;
  notices: ReactNode;
  showJumpToLatest: boolean;
  returnToLatest: () => void;
  canSend: boolean;
  showStop: boolean;
  stopping: boolean;
  paused: boolean;
  voiceCallActive: boolean;
  send: (event: FormEvent) => void;
  canSendSticker: boolean;
  sendSticker: (sticker: SentSticker) => void;
  notify: (message: string) => void;
  stop: () => void;
  onAttach?: () => void;
  onFocusChange?: (focused: boolean) => void;
  onStickersChange?: (open: boolean) => void;
  keepComposerFocus: (event: ReactMouseEvent) => void;
}) {
  const { draft, draftReferences, feedPost, visibleReply, goalReference, hasDraftText, hasContent, tray, multiline, form, input, dictation, dictationSetup, setDictationSetup,
    dictationSending, recordingBar, updateDraft, updateDraftReferences, toggleDictation, discardDictation, openAddPanel, addFiles } = composer;

  const [stickers, setStickers] = useState(false);
  const picker = useRef<HTMLInputElement>(null);
  const rows = multiline || quick;
  const stickerTray = useStickerTray(form, stickers, setStickers, onStickersChange);

  const closeStickers = useRef(() => {});
  closeStickers.current = () => setStickers(false);
  useEffect(() => setStickers(false), [session?.id]);

  useEffect(() => {
    if (!mobile) return;

    let pressStartedInComposer = false;

    function trackPress(event: PointerEvent) {
      pressStartedInComposer = event.button === 0 && event.target instanceof Node && Boolean(form.current?.contains(event.target));
      form.current?.toggleAttribute("data-glass-pressed", pressStartedInComposer);
    }

    function releasePress() {
      form.current?.removeAttribute("data-glass-pressed");
    }

    function dismissKeyboard(event: MouseEvent) {
      // The composer can move between pointer down and click when the keyboard opens.
      const startedInside = event.detail > 0 && pressStartedInComposer;
      pressStartedInComposer = false;
      if (startedInside || !(event.target instanceof Element) || form.current?.contains(event.target)
        || event.target.closest("[data-reply-to-message], [data-reply-swipe-complete], [data-keep-composer-focused]")) return;
      if (document.activeElement === input.current) input.current?.blur();
      if (!event.target.closest("[data-sticker-tray], [role=menu], [role=dialog]")) closeStickers.current();
    }

    document.addEventListener("pointerdown", trackPress, true);
    document.addEventListener("pointerup", releasePress, true);
    document.addEventListener("pointercancel", releasePress, true);
    document.addEventListener("click", dismissKeyboard, true);
    return () => {
      document.removeEventListener("pointerdown", trackPress, true);
      document.removeEventListener("pointerup", releasePress, true);
      document.removeEventListener("pointercancel", releasePress, true);
      document.removeEventListener("click", dismissKeyboard, true);
    };
  }, [mobile]);

  return (
    <div ref={dock} data-composer-dock="" className={cn("z-10", quick ? "px-3" : "px-4", mobile
      ? cn("pointer-events-none absolute inset-x-0 bottom-0", stickers ? "pb-0" : "pb-[var(--sprout-keyboard-gap,calc(8px+var(--sprout-dock,0px)))]", stickerTray.moving && trayMotion)
      : quick ? "relative shrink-0 pb-3" : "relative shrink-0 pb-[max(16px,env(safe-area-inset-bottom))]")}>
      <div className="relative mx-auto w-full max-w-3xl min-w-0">
        <div className="pointer-events-none absolute inset-x-0 bottom-full flex flex-col items-center gap-2 pb-2">
          {(showJumpToLatest || historical) && (
            <button
              type="button"
              aria-label="跳到最新消息"
              title="跳到最新消息"
              data-testid="chat-jump-to-latest"
              data-history-window={historical || undefined}
              data-keep-composer-focused
              // The 44 px target keeps 5 px around the circle; with the stack's 8 px that leaves 20 px above the composer.
              className="group pointer-events-auto mb-[7px] grid size-11 place-items-center rounded-full focus-visible:outline-2 focus-visible:outline-offset-2"
              onMouseDown={keepComposerFocus}
              onClick={returnToLatest}
            >
              <span aria-hidden="true" style={{ backgroundColor: userColors.background, color: userColors.foreground }}
                className={cn(glassSurface, "grid size-[34px] place-items-center bg-none motion-safe:transition-[scale] motion-safe:duration-150 motion-safe:ease-out motion-safe:group-active:scale-[1.05]")}>
                <Glyph name="chevron.down" size={15} weight="semibold" />
              </span>
            </button>
          )}
          {notices}
        </div>
        {historical ? (
          <Button type="button" variant="glass" className="pointer-events-auto min-h-11 w-full rounded-full" onClick={returnToLatest}
            data-testid="chat-return-to-latest">回到最新对话</Button>
        ) : (
          <form
            ref={form}
            data-testid="sprout-composer"
            data-glass-bottom={mobile || undefined}
            onSubmit={send}
            onMouseDown={(event) => {
              if (event.target instanceof Element && event.target.closest("button")) keepComposerFocus(event);
            }}
            className={cn(
              glassField,
              "pointer-events-auto relative flex w-full min-w-0 flex-col focus-within:border-black/12 dark:focus-within:border-white/16",
              mobile
                ? cn(tray.items.length ? "rounded-[24px]" : "rounded-[28px]", "px-[5px] motion-safe:focus-within:scale-[1_1.04] motion-safe:active:scale-[1_1.05] motion-safe:data-[glass-pressed]:scale-[1_1.05]")
                : quick ? "rounded-[22px] border-transparent px-3 pt-[15px] pb-3 shadow-[0_6px_16px_#11111224,0_8px_32px_#1111121a] focus-within:border-transparent motion-safe:focus-within:scale-100 motion-safe:active:scale-100 dark:border-transparent dark:bg-[#232325] dark:focus-within:border-transparent"
                : "rounded-[32px] p-3",
            )}
          >
            {feedPost && <ComposerReference kind="feed_post" author={assistant} text={feedPost.title} mobile={mobile}
              clear={() => updateDraftReferences({ ...draftReferences.current, feedPost: undefined })} />}
            {visibleReply && <ComposerReference kind="message" author={visibleReply.fromUser ? "你" : assistant}
              text={visibleReply.summary || (visibleReply.fromUser ? "你的消息" : "助理的消息")} mobile={mobile}
              picture={visibleReply.stickerId && api.stickerURL(visibleReply.stickerId)}
              clear={() => updateDraftReferences({ ...draftReferences.current, messageReply: undefined })} />}
            {goalReference && <ComposerReference kind="goal" author={assistant} text={goalReference.title} mobile={mobile}
              clear={() => updateDraftReferences({ ...draftReferences.current, goalReference: undefined })} />}
            {tray.items.length > 0 && <ComposerAttachmentTray items={tray.items} retry={tray.retry} remove={tray.remove}
              notice={tray.modelMissesPictures ? "当前模型看不到图片内容" : undefined} />}
            <div data-multiline={rows || undefined} className={cn("relative flex min-h-8 min-w-0 items-center motion-safe:transition-[padding] motion-safe:duration-[175ms] motion-safe:ease-out",
              recordingBar ? hasDraftText ? "ps-2.5 pe-2.5" : "hidden" : rows ? mobile ? "ps-2.5 pe-2.5 pb-[42px]" : quick ? cn("ps-2 pe-2 pb-[47px]", tray.items.length > 0 && "mt-2.5") : "ps-1 pe-1 pb-10"
                : mobile ? "ps-[38px] pe-[70px]" : "ps-10 pe-[78px]")}>
              <label htmlFor="message-draft" className="sr-only">给 Sprout 发送消息</label>
              <Textarea
                ref={input}
                id="message-draft"
                rows={1}
                value={draft}
                placeholder={composerPlaceholder(session, sideChat && !session, mobile || quick)}
                maxLength={32000}
                enterKeyHint="send"
                readOnly={dictation.active}
                aria-busy={dictation.active || undefined}
                onChange={(event) => updateDraft(event.target.value)}
                onFocus={() => { onFocusChange?.(true); stickerTray.yield(); }}
                onBlur={() => onFocusChange?.(false)}
                onKeyDown={(event) => {
                  if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing && event.nativeEvent.keyCode !== 229) {
                    event.preventDefault();
                    form.current?.requestSubmit();
                  }
                }}
                className={cn(
                  "block min-h-6 max-h-48 w-full min-w-0 resize-none overflow-y-auto placeholder-shown:overflow-hidden placeholder-shown:text-ellipsis placeholder-shown:whitespace-nowrap rounded-none border-0 bg-transparent dark:bg-transparent p-0 leading-6 text-[#111112] dark:text-[#f4f4f4] shadow-none focus-visible:border-transparent focus-visible:outline-none focus-visible:ring-0",
                  mobile ? "min-h-[42px] py-[9px] text-[17px] placeholder:text-[#989d9d] dark:placeholder:text-[#adadad]" : "text-base placeholder:text-[#0007115e] dark:placeholder:text-[#adadad] md:text-[15px]",
                )}
              />
            </div>
            {recordingBar && <DictationBar dictation={dictation} discard={discardDictation} sendColors={userColors} sendIcon={<Glyph name="send" size={22} weight="semibold" />} />}
            <div className={cn("absolute flex", recordingBar && "hidden", mobile ? "start-1.5 bottom-[5.75px]" : "start-3 bottom-3")}>
              <Button type="button" title="添加文件" aria-label="添加文件" variant="quiet" size="icon" className={cn(glassPress, "size-8", mobile ? "text-[#101010] dark:text-[#f4f4f4]" : "text-[#111112] dark:text-[#f4f4f4]")} onClick={mobile ? openAddPanel : quick ? () => picker.current?.click() : onAttach}>
                {/* Desktop: the plus, 13 pt of ink centred on the composer. */}
                {mobile ? <Glyph name="composer.plus" size={26} /> : <DesktopIcon name="plus" size={17.5} />}
              </Button>
            </div>
            {quick && session && <QuickFiles picker={picker} add={(files) => void addFiles(files)} />}
            <div className={cn("absolute flex items-center", recordingBar && "hidden", mobile ? "end-1.5 bottom-[5.75px]" : "end-3 bottom-3")}>
              {/* The send button takes this place once there is something to send. */}
              {!hasContent && !showStop && !dictationSending && (mobile
                ? <Button type="button" title={stickers ? "键盘" : "表情包"} aria-label={stickers ? "键盘" : "表情包"} aria-expanded={stickers} data-testid="composer-stickers" variant="quiet" size="icon"
                  className={cn(glassPress, "order-1 ms-0.5 me-0.5 size-8 text-[#101010] dark:text-[#f4f4f4]")}
                  onClick={() => { if (stickers) input.current?.focus({ preventScroll: true }); else { stickerTray.open(); input.current?.blur(); } }}>
                  <Glyph name={stickers ? "keyboard" : "sticker"} size={26} /></Button>
                : <StickerPopover open={stickers} onOpenChange={setStickers} beside={form} canSend={canSendSticker} send={sendSticker} notify={notify}
                  trigger={<Button type="button" title="表情包" aria-label="表情包" data-testid="composer-stickers" variant="quiet" size="icon"
                    className={cn(glassPress, "order-1 ms-1 size-8 text-[#101010] dark:text-[#f4f4f4]")}>
                    <Glyph name="sticker" size={19} /></Button>} />)}
              <Button type="button" title={dictationLabel(dictation.phase)} aria-label={dictationLabel(dictation.phase)} aria-pressed={dictation.active}
                data-testid="composer-dictation" data-dictation={dictation.phase} variant="quiet" size="icon"
                aria-hidden={voiceCallActive || undefined} tabIndex={voiceCallActive ? -1 : undefined}
                className={cn(glassPress, "size-8 motion-safe:transition-opacity motion-safe:duration-200", (voiceCallActive || dictationSending) && "pointer-events-none opacity-0",
                  dictation.active && !dictationSending ? "text-[#ff3b30] motion-safe:animate-pulse dark:text-[#ff453a]"
                    : mobile ? "text-[#101010] dark:text-[#f4f4f4]" : "text-[#111112] dark:text-[#f4f4f4]",
                  dictation.phase === "finishing" && !dictationSending && "opacity-60")}
                onClick={toggleDictation}>
                {mobile ? <Glyph name="mic" size={26} /> : <DesktopIcon name="microphone" size={17.5} />}
              </Button>
              {/*
                R5-UI-10 / R6-BUG-02: the send button fades and scales in when the draft has text, and collapses
                cleanly to zero width and zero opacity (`disabled:opacity-0 invisible`) when empty so `buttonVariants`
                `disabled:opacity-50` never leaves a half-scale residual icon. While hidden or fading out it cannot
                be clicked, focused, read by assistive technology, or accidentally submit.
              */}
              <span
                data-slot="composer-trailing"
                className={cn(
                  "relative grid h-8 place-items-center motion-safe:transition-[width,margin] motion-safe:duration-200 motion-safe:ease-out motion-reduce:transition-none",
                  hasContent || showStop || dictationSending ? "ms-1 w-8" : "ms-0 w-0 overflow-hidden",
                )}
              >
                <Button
                  type="submit"
                  aria-label="发送消息"
                  title="发送"
                  variant="secondary"
                  size="icon-sm"
                  data-testid="chat-send"
                  aria-hidden={!hasContent || undefined}
                  tabIndex={hasContent ? undefined : -1}
                  inert={!hasContent}
                  disabled={!canSend}
                  onClick={(event) => {
                    if (!canSend) {
                      event.preventDefault();
                      event.stopPropagation();
                    }
                  }}
                  style={{ backgroundColor: userColors.background, color: userColors.foreground }}
                  className={cn(
                    "absolute rounded-full touch-manipulation motion-safe:transition-[opacity,scale,visibility,background-color,box-shadow] motion-safe:[transition-behavior:allow-discrete] motion-safe:duration-200 motion-safe:ease-out motion-reduce:transition-none",
                    hasContent
                      ? cn("visible scale-100 opacity-100", canSend && "motion-safe:active:scale-[1.05]")
                      : "pointer-events-none invisible scale-50 opacity-0 disabled:opacity-0",
                  )}
                >
                  {mobile ? <Glyph name="send" size={22} weight="semibold" /> : <DesktopIcon name="arrowUp" size={17.5} />}
                </Button>
                {dictationSending && <span role="status" aria-label="正在识别后发送" data-testid="composer-dictation-sending"
                  style={{ backgroundColor: userColors.background, color: userColors.foreground }}
                  className="absolute z-10 grid size-8 place-items-center rounded-full"><DictationSpinner /></span>}
                {showStop && !dictationSending && (
                  <Button
                    type="button"
                    aria-label="停止"
                    title="停止"
                    data-testid="chat-stop"
                    variant="secondary"
                    size="icon-sm"
                    className={cn(glassPress, "absolute rounded-full motion-safe:animate-[sprout-pop-in_220ms_cubic-bezier(0.3,1.4,0.5,1)]", stopping && "opacity-50")}
                    disabled={stopping || paused}
                    onClick={stop}
                    style={{ backgroundColor: userColors.background, color: userColors.foreground }}
                  >
                    <Glyph name="stop" size={24} />
                  </Button>
                )}
              </span>
            </div>
          </form>
        )}
      </div>
      {mobile && <div data-sticker-tray="" inert={!stickers} style={{ "--tray": `${stickerTray.height}px` } as CSSProperties}
        className={cn("pointer-events-auto -mx-4 overflow-hidden", stickers ? "mt-2 h-[max(0px,calc(var(--tray)-var(--sprout-keyboard-height,0px)))]" : "h-0", stickerTray.moving && trayMotion)}>
        {stickerTray.shown && <div className="h-(--tray) rounded-t-[26px] border-t border-black/6 bg-[#fcfcfc] dark:border-white/12 dark:bg-[#292929]">
          <StickerGrid mobile canSend={canSendSticker} send={sendSticker} notify={notify} />
        </div>}
      </div>}
      {dictationSetup && <ModelSetupSheet role="speech" close={() => setDictationSetup(false)} saved={(notice) => {
        void recheckDictation();
        notify(notice);
        needsHTTPS();
      }} />}
    </div>
  );
}

const trayMotion = "motion-safe:transition-[height,margin,padding] motion-safe:duration-[280ms] motion-safe:ease-[cubic-bezier(0.2,0.9,0.25,1)]";

/**
 * The stickers in the keyboard's place on a phone: as high as the keyboard was, and still while one changes into the
 * other. Only opening and closing without a keyboard moves.
 */
function useStickerTray(form: RefObject<HTMLFormElement | null>, open: boolean, setOpen: (open: boolean) => void, changed?: (open: boolean) => void) {
  const [height, setHeight] = useState(320);
  const [moving, setMoving] = useState(false);
  const [shown, setShown] = useState(false);
  const report = useRef(changed);
  report.current = changed;
  const wasOpen = useRef(open);
  const still = useRef(false);

  useLayoutEffect(() => {
    if (open === wasOpen.current) return;
    wasOpen.current = open;
    setMoving(!still.current);
    if (open) setShown(true);
    else if (still.current) setShown(false);
    still.current = false;
    report.current?.(open);
    // Without a transition (reduced motion) no event ends it.
    const timer = window.setTimeout(() => { setMoving(false); if (!open) setShown(false); }, 340);
    return () => window.clearTimeout(timer);
  }, [open]);

  const occluded = () => parseFloat(form.current?.closest<HTMLElement>("[data-testid=sprout-mobile-shell]")?.style.getPropertyValue("--sprout-keyboard-height") || "0");
  return {
    height, moving, shown,
    open() {
      const keyboard = occluded();
      if (keyboard > 200) setHeight(Math.round(keyboard));
      still.current = keyboard > 200;
      setOpen(true);
    },
    /** The field was tapped: the stickers stay until the keyboard covers them, or leave if none comes. */
    yield() {
      if (!open) return;
      const viewport = window.visualViewport;
      const close = (covered: boolean) => {
        window.clearTimeout(timer);
        viewport?.removeEventListener("resize", arrived);
        still.current = covered;
        setOpen(false);
      };
      const arrived = () => { if (occluded() > 200) close(true); };
      const timer = window.setTimeout(() => close(occluded() > 200), 600);
      viewport?.addEventListener("resize", arrived);
    },
  };
}

function composerPlaceholder(session: Session | undefined, newSideChat: boolean, mobile: boolean) {
  if (newSideChat) return "在新旁聊中发消息";
  if (session && session.kind && session.kind !== "chat" && session.title) return `在${session.title}中发消息`;
  // The desktop main chat composer reads just “消息”.
  return mobile ? "发消息" : "消息";
}

/** List position in the scroll container's content coordinates, independent of offsetParent. */
function dictationLabel(phase: ReturnType<typeof useDictation>["phase"]) {
  switch (phase) {
    case "starting": return "正在开始听写";
    case "recording": return "停止听写";
    case "finishing": return "正在识别";
    default: return "语音输入";
  }
}

function ComposerReference({ kind, author, text, picture, clear, mobile }: {
  kind: "feed_post" | "message" | "goal"; author: string; text: string; picture?: string; clear: () => void; mobile: boolean;
}) {
  const options = {
    feed_post: { label: `${term.feed}引用`, slot: "feed-discussion-reference" },
    message: { label: "消息引用", slot: "message-reply-reference" },
    goal: { label: `${term.goal}引用`, slot: "goal-discussion-reference" },
  }[kind];
  const trailingClose = kind !== "feed_post";
  return (
    <div aria-label={options.label} role="group" data-slot={options.slot}
      className={cn("min-w-0 rounded-[18px] bg-black/[0.05] px-3 pt-2 pb-2.5 dark:bg-white/[0.08]",
        mobile ? "mx-[7px] mt-[7px] mb-2" : "mb-3", trailingClose && "relative pe-11", picture && "ps-[58px]")}>
      {picture && <img src={picture} alt="" className="absolute start-[30px] top-1/2 max-h-9 max-w-9 -translate-1/2 rounded-[6px]" />}
      <div className="flex min-w-0 items-center justify-between gap-2">
        <span className="truncate text-[12px] leading-4 text-[#65696d] dark:text-[#b7b9bc]">正在回复{author}</span>
        <Button type="button" variant="quiet" size="icon-xs" title="忽略引用" aria-label={`清除${options.label}`}
          className={trailingClose ? "absolute end-0 top-1/2 size-11 -translate-y-1/2 bg-transparent text-[#111112] dark:text-[#f4f4f4]"
            : "relative size-5 bg-white/75 text-[#111112] shadow-[0_2px_8px_#11111214] after:absolute after:-inset-1.5 dark:bg-white/12 dark:text-[#f4f4f4]"}
          onClick={clear}>
          <Glyph name="close" size={trailingClose ? 18 : 12} />
        </Button>
      </div>
      <p title={text} className="truncate text-[14px] leading-5 text-[#111112] dark:text-[#f4f4f4]">{text}</p>
    </div>
  );
}
