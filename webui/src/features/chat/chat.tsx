import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ComponentProps, CSSProperties, FormEvent, MouseEvent as ReactMouseEvent, RefObject } from "react";
import { Failure } from "@/components/ui/feedback";
import { api, APIError, isConnectionFailure, newRequestID } from "@/client/api";
import type { Artifact, GoalCategory, GoalIntent, Identity, Message, MessageCard, MessageQuote, OwnedGoal, ServiceModelSettings, Session } from "@/client/api";
import { cancellableChat, errorMessage } from "@/client/format";
import { activityAPI } from "@/features/activity/activity-api";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { portraitSizeMetrics, useHeaderPortraitSize } from "@/lib/browser-theme";
import { term } from "@/lib/skin-theme";
import { useBubbleColors } from "@/features/identity/bubble-colors";
import { AddPanel } from "./add-panel";
import { stopAudio } from "@/lib/audio-player";
import { FloatingAudio } from "./floating-audio";
import { useOnboarding } from "@/features/onboarding/use-onboarding";
import { ChatDetails } from "./chat-details";
import type { ChatSelection } from "./chat-details";
import { Composer } from "./composer";
import { sameAttachments } from "./composer-attachments";
import { choiceText } from "./message-layout";
import { isPicture, quoteName, readyFile } from "./message-media";
import { deleteExplained } from "./message-menu";
import type { PictureReply } from "./picture-viewer";
import { sameGoalReference, sameReply } from "./submission";
import type { CachedChatDraft, ChatDraftSeed, Submission } from "./submission";
import { Transcript } from "./transcript";
import type { LocateOutcome, useConversation } from "./use-conversation";
import { useDraft } from "./use-draft";
import { useMessageLocator, useRevealTarget } from "./use-message-locator";
import type { LocateTarget } from "./use-message-locator";
import { useMessageQueue } from "./use-message-queue";
import type { StartSideChat } from "./use-message-queue";
import { useStable } from "./use-stable";
import { useTimelineRows } from "./use-timeline-rows";
import { useTranscriptScroll } from "./use-transcript-scroll";
import { cardSummary, widgetParts, widgetText } from "./widget";
import { stickerText } from "@/features/stickers/sticker-text";
import { useToast } from "@/components/ui/toast";
import { addPictureSticker, loadStickers, setStickerFavorite } from "@/features/stickers/stickers";
import type { SentSticker } from "@/features/stickers/stickers";

export type ChatStart = { id: string; text: string; category?: GoalCategory; sessionID: string };

interface ChatProps {
  session?: Session;
  conversation: ReturnType<typeof useConversation>;
  recovery: ReturnType<typeof useConnectionRecovery>;
  canCompose: boolean;
  composerDrafts: RefObject<Map<string, CachedChatDraft>>;
  inventoryRevision: number;
  modelOverride?: string;
  hasTextModel: boolean;
  onModelsUpdated?: (snapshot: ServiceModelSettings) => void;
  identity: Identity;
  startSideChat?: StartSideChat;
  /** A side chat, or the draft of one. */
  sideChat?: boolean;
  onActivity: (session: Session, adopt?: boolean, composerClosed?: boolean) => void;
  /** Opens the desktop's file panel. Phones have their own add panel and tray. */
  onAttach?: () => void;
  /** A message or sticker went out from the composer. */
  onSent?: () => void;
  /** Shows why dictation or an attachment did not work. */
  onNotice: (message: string) => void;
  /** A voice call holds the microphone: dictation stops and its button fades out for the call (iOS composer). */
  voiceCallActive?: boolean;
  /** Replaces the phone header's height above the transcript, as for the enlarged call portrait (a CSS length). */
  headerInset?: string;
  /** `card` is the card the app opens from. */
  onOpenApp?: (id: string, card?: HTMLElement) => void;
  onOpenConnectorSettings?: (id?: string) => void;
  onGoalConversation?: (goal: OwnedGoal, intent?: GoalIntent) => void;
  /** Starts an idea that a message quotes. */
  executeIdea?: ComponentProps<typeof ChatDetails>["executeIdea"];
  mobile?: boolean;
  keyboard?: boolean;
  onFocusChange?: (focused: boolean) => void;
  /** The stickers took the keyboard's place on a phone, or left it. */
  onStickersChange?: (open: boolean) => void;
  draftSeed?: ChatDraftSeed;
  onDraftSeedConsumed?: () => void;
  chatStart?: ChatStart;
  onChatStartConsumed?: (id: string) => void;
  locateTarget?: LocateTarget;
  onLocateSettled?: (id: number, outcome: LocateOutcome) => void;
}

export function Chat({
  session,
  conversation,
  recovery,
  canCompose,
  composerDrafts,
  inventoryRevision,
  modelOverride,
  hasTextModel,
  onModelsUpdated,
  identity,
  startSideChat,
  sideChat = false,
  onActivity,
  onAttach,
  onSent,
  onNotice,
  voiceCallActive = false,
  headerInset,
  onOpenApp,
  onOpenConnectorSettings,
  onGoalConversation,
  executeIdea,
  mobile = false,
  keyboard = false,
  onFocusChange,
  onStickersChange,
  draftSeed,
  onDraftSeedConsumed,
  chatStart,
  onChatStartConsumed,
  locateTarget,
  onLocateSettled,
}: ChatProps) {
  const { messages, work, refresh, reactToMessage, deleteMessage, historical, pagedOlder } = conversation;
  const [error, setError] = useState("");
  const [stopping, setStopping] = useState<string>();
  const [selection, setSelection] = useState<ChatSelection>({});
  const select = useCallback((change: ChatSelection) => setSelection((previous) => ({ ...previous, ...change })), []);
  const toast = useToast();
  useEffect(() => { void loadStickers(); }, []);
  useEffect(() => stopAudio, [session?.id]);
  const mounted = useRef(false);
  const activeConversation = useRef({ id: session?.id, refresh });
  const previousChatStart = useRef<string>(undefined);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  useLayoutEffect(() => {
    activeConversation.current = { id: session?.id, refresh };
  }, [session?.id, refresh]);

  const portraitSize = useHeaderPortraitSize();
  const mobileHeaderHeight = portraitSizeMetrics(portraitSize).headerHeight;

  const userColors = useBubbleColors(identity.avatar);

  const composer = useDraft({ session, refresh, composerDrafts, mobile, voiceCallActive, onNotice, draftSeed, onDraftSeedConsumed });
  const { draft, draftValue, draftReferences, goalReference, goalReferenceBlocked, blockedGoalReference, hasContent, tray, input, dictation,
    updateDraft, updateDraftReferences } = composer;
  const sessionWork = useMemo(() => work.filter((item) => item.sessionId === session?.id), [work, session?.id]);
  const onboarding = useOnboarding({
    primaryID: session?.isPrimary && session.kind === "chat" && !session.archived && !sideChat ? session.id : undefined,
    subscribed: conversation.connected,
    work: sessionWork,
    paused: Boolean(recovery.phase),
    reportFailure: recovery.reportFailure,
  });
  const queue = useMessageQueue({ session, messages, work, sessionWork, historical, hasTextModel, modelOverride, recovery, startSideChat, onActivity,
    activeConversation, mounted, scrollPanel: { get current() { return scroll.scrollPanel.current; } },
    scrollToLatest: () => scroll.scrollToLatest(), restoreDraft: composer.restoreDraft, setError,
    onboardingWorkID: onboarding.state?.workId });
  const { pendingWork, visibleOutgoing } = queue;

  // The server-triggered welcome streams no reply text, so its turn is recognised through the onboarding state.
  const rootChats = sessionWork
    .map((item) => item.id === onboarding.state?.workId && item.kind !== "chat" ? { ...item, kind: "chat" } : item)
    .filter((item) => item.kind === "chat" && !item.parentId);

  const running = cancellableChat([...rootChats, ...pendingWork]);

  // Before the service accepts a message there is no turn to wait for: the message shows first, the dots follow it.
  const waiting = running && !running.waitingApprovalId ? running.id : undefined;

  const canOpenApp = Boolean(onOpenApp);
  const rows = useTimelineRows({ session, messages, visibleOutgoing, historical, replyRows: conversation.replyRows, waiting, sessionWork, pendingWork, mobile, canOpenApp });
  const target = useRevealTarget();
  const scroll = useTranscriptScroll({
    session, conversation, rows, pinnedKeys: target.pinnedKeys, mobile, activeConversation, mounted,
    keepPlace: Boolean(target.reveal || locateTarget),
    // At the latest message, the last row stays on the bottom edge when the keyboard, the composer's height
    // (multiline, references) or the transcript changes; a reader scrolled back is left where they are.
    fitOn: [messages, visibleOutgoing, keyboard, composer.multiline, composer.recordingBar, composer.feedPost, composer.visibleReply,
      goalReference, tray.items.length, mobileHeaderHeight, headerInset],
  });
  const { referenceNotice, locatingReference, searchHighlight, locateMessageReference } = useMessageLocator({
    session, conversation, recovery, target, scroll, activeConversation, mounted, locateTarget, onLocateSettled });

  // Cold start: if models become configured (via onboarding card or another client) after initial load, refresh inventory so options & composer unlock immediately.
  const onboardingActive = Boolean(onboarding.state && onboarding.notice?.kind !== "model_unavailable" && onboarding.state.phase !== "not_started");
  const hasQuickReplies = messages.some((item) => item.role === "assistant" && item.quickReplies?.options?.length && !item.quickReplies.selectedId);
  useEffect(() => {
    if (hasTextModel || recovery.phase || !onModelsUpdated || (!onboardingActive && !hasQuickReplies)) return;
    const controller = new AbortController();
    void api.serviceModelSettings(controller.signal).then((snapshot) => {
      if (!controller.signal.aborted) onModelsUpdated(snapshot);
    }).catch(() => undefined);
    return () => controller.abort();
  }, [hasTextModel, recovery.phase, onModelsUpdated, onboardingActive, hasQuickReplies]);

  const canOpenConnectors = (session?.kind === "chat" || session?.kind === "side_chat") && !session.archived && !recovery.phase;
  const canSend = !historical && !recovery.phase && canCompose && hasContent && tray.ready && hasTextModel
    && (!composer.messageReply || Boolean(composer.visibleReply)) && !blockedGoalReference;
  const canSendSticker = !historical && !recovery.phase && canCompose && hasTextModel;
  const showStop = !hasContent && Boolean(running) && !historical;

  useEffect(() => {
    if (historical || recovery.isPaused() || !canCompose || !chatStart || previousChatStart.current === chatStart.id || session?.id !== chatStart.sessionID || !hasTextModel) return;
    previousChatStart.current = chatStart.id;
    queue.queueMessage({ id: chatStart.id, text: chatStart.text, model: modelOverride, goalCategory: chatStart.category });
    onChatStartConsumed?.(chatStart.id);
  }, [chatStart, modelOverride, hasTextModel, onChatStartConsumed, recovery.isPaused, session?.id, canCompose, historical]);

  function keepComposerFocus(event: ReactMouseEvent) {
    // Avoid moving a tapped button as the mobile keyboard closes before click.
    if (mobile && event.button === 0 && input.current === document.activeElement) event.preventDefault();
  }

  function send(event: FormEvent) {
    event.preventDefault();
    const text = draftValue.current.trim();
    const references = draftReferences.current;
    if (historical || recovery.isPaused() || !canCompose || (!text && tray.isEmpty()) || !tray.ready || !hasTextModel) return;
    if (references.messageReply && references.messageReply.sessionID !== session?.id) return;
    if (references.goalReference && goalReferenceBlocked(references.goalReference)) return;
    const previous = queue.failures.find(({ connection, submission }) => (connection || !submission.goalCategory) && submission.text === text
      && (connection || submission.model === modelOverride) && submission.feedPostId === references.feedPost?.id
      && sameReply(submission.messageReply, references.messageReply)
      && sameGoalReference(submission.goalReference, references.goalReference) && sameAttachments(submission.media, tray.items));
    dictation.cancel();
    const media = tray.take();
    composer.clearDraft();
    setError("");
    if (previous) retryFailed(previous.submission);
    else queue.queueMessage({ text, model: modelOverride, id: newRequestID(), feedPostId: references.feedPost?.id, media, ...references });
    onSent?.();
  }

  /** Goes out at once as its own message. The words being written stay in the composer. */
  function sendSticker({ id, title, mediaType, width, height }: SentSticker) {
    if (!canSendSticker) return;
    const { messageReply } = draftReferences.current;
    const answers = messageReply?.sessionID === session?.id ? messageReply : undefined;
    if (answers) updateDraftReferences({ ...draftReferences.current, messageReply: undefined });
    setError("");
    queue.queueMessage({ id: newRequestID(), text: "", model: modelOverride, sticker: { id, title, mediaType, width, height }, messageReply: answers });
    onSent?.();
  }

  function retryFailed(submission: Submission) {
    if (historical || recovery.isPaused() || !canCompose || queue.isQueued(submission.id)) return;
    if (submission.messageReply && submission.messageReply.sessionID !== session?.id) return;
    if (submission.goalReference && goalReferenceBlocked(submission.goalReference)) return;
    const references = draftReferences.current;
    if (!submission.goalCategory && submission.feedPostId === references.feedPost?.id && draftValue.current.trim() === submission.text
        && sameReply(submission.messageReply, references.messageReply)
        && sameGoalReference(submission.goalReference, references.goalReference)
        && (tray.isEmpty() || sameAttachments(submission.media, tray.items))) {
      tray.take();
      composer.clearDraft();
    }
    queue.forgetFailure(submission.id);
    queue.queueMessage(submission);
  }

  /** `card` is the page inside the message that was held; the quote then names it. */
  function reply(message: Message, card?: MessageCard) {
    if (!session || !canCompose) return;
    const summary = card?.kind === "sticker" ? stickerText(card.title) : card ? card.title || cardSummary(card) || "互动卡片" : widgetText(widgetParts(message, session.id)).trim().replace(/\s+/gu, " ").slice(0, 240);
    // A message without words is answered through its file, or by the name of its card.
    const only = summary ? undefined : readyFile(message);
    const named = summary || (only ? quoteName(only) : (message.cards?.[0]?.title ?? message.replyTo?.title));
    if (!named) return;
    updateDraftReferences({ ...draftReferences.current, messageReply: { sessionID: session.id, id: message.id, summary: named, fromUser: message.role === "user",
      image: only && isPicture(only) ? { artifactId: only.id } : undefined, ...card?.kind === "sticker" ? { stickerId: card.id } : { widgetId: card?.id } } });
    if (!mobile) input.current?.focus({ preventScroll: true });
  }

  /** Sends what was written in the picture viewer as an answer to the message the picture belongs to. */
  function replyToPicture(item: Artifact, { text, points, times, media }: PictureReply) {
    const message = messages.find((candidate) => candidate.attachments?.some(({ id }) => id === item.id));
    if (!session || !message) return;
    queue.queueMessage({ id: newRequestID(), text, model: modelOverride, media,
      messageReply: { sessionID: session.id, id: message.id, summary: quoteName(item),
        fromUser: message.role === "user", image: { artifactId: item.id, points, times } } });
  }

  /** Answers with one of the offered pictures, quoting it. */
  function pickPicture(message: Message, item: Artifact) {
    if (!session || !item.choice) return;
    queue.queueMessage({ id: newRequestID(), text: choiceText(item.choice.number), model: modelOverride, media: [], messageReply: { sessionID: session.id,
      id: message.id, summary: item.choice.title || "图片", fromUser: false, image: { artifactId: item.id } } });
  }

  function openReference(reference: MessageQuote) {
    if (reference.kind !== "message") {
      select({ reference });
      return;
    }
    void locateMessageReference(reference.id);
  }

  function requestDelete(messageID: string) {
    if (!deleteMessage) return;
    if (deleteExplained()) void performDelete(messageID);
    else select({ deleting: messageID });
  }

  async function performDelete(messageID: string) {
    if (!deleteMessage) return;
    setError("");
    try {
      await deleteMessage(messageID);
    } catch (failure) {
      if (mounted.current && !isConnectionFailure(failure)) {
        setError(failure instanceof APIError && failure.status === 404 ? "这条消息已不可删除，请刷新后查看。" : errorMessage(failure));
      }
    }
  }

  async function stopRunning() {
    if (!running || stopping || recovery.isPaused()) return;
    const id = running.id;
    setStopping(id);
    setError("");
    try {
      // Stop by work ID even before the first tool creates an activity.
      await activityAPI.stop(id);
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof APIError && failure.status === 404) setError("这轮回复已结束或找不到，请刷新会话。");
      else if (isConnectionFailure(failure)) recovery.reportFailure();
      else setError(errorMessage(failure));
    } finally {
      if (mounted.current) setStopping((current) => current === id ? undefined : current);
    }
  }

  function returnToLatest() {
    if (historical || pagedOlder) {
      conversation.returnToLatest();
      target.setReveal(undefined);
      scroll.scrollToLatest();
      return;
    }
    scroll.animateToLatest();
  }

  // The same functions for every row and every render, so scrolling and typing leave the rows alone.
  const actions = {
    onMenuOpenChange: useCallback((messageID: string, open: boolean) => {
      target.setActiveMenuKey((current) => (open ? messageID : current === messageID ? undefined : current));
    }, []),
    onDismissKeyboard: useStable(() => { if (document.activeElement === input.current) input.current?.blur(); }),
    onReact: useStable((message: Message, emoji: string) => reactToMessage?.(message.id, emoji) ?? Promise.resolve()),
    onReply: useStable(reply),
    onDelete: useStable((message: Message) => requestDelete(message.id)),
    onChoose: useStable((message: Message, choice: string) => queue.chooseReply(message.id, choice)),
    onPickPicture: useStable(pickPicture),
    onFavorite: useStable((id: string, favorite: boolean) => void setStickerFavorite(id, favorite)
      .then(() => toast.show(favorite ? "已收藏" : "已取消收藏"), (problem: unknown) => toast.show(errorMessage(problem)))),
    onAddSticker: useStable((item: Artifact) => {
      if (session) void addPictureSticker(session.id, item.id).then(() => toast.show("已添加到表情包"), (problem: unknown) => toast.show(errorMessage(problem)));
    }),
    onOpenApp: useStable((id: string, card?: HTMLElement) => {
      scroll.rememberPlace();
      onOpenApp?.(id, card);
    }),
    onOpenReference: useStable(openReference),
    onOpenConnectorSettings: useStable((id?: string) => onOpenConnectorSettings?.(id)),
    onOpenAttachment: useStable((id: string) => select({ attachment: id })),
    keepComposerFocus: useStable(keepComposerFocus),
  };
  const cards = useMemo(() => rows.flatMap(({ blocks }) => blocks.flatMap((block) => block.kind === "widget" ? [block.reference] : [])).reverse(), [rows]);
  const cardReserved = useStable(scroll.reserveCard);

  const mobileTopStyle: CSSProperties | undefined = mobile
    ? { "--sprout-chat-header-offset": headerInset ?? `${mobileHeaderHeight + 10}px` } as CSSProperties
    : headerInset ? { "--sprout-chat-header-offset": headerInset } as CSSProperties : undefined;

  return (
    <section ref={scroll.surface} aria-label="对话" style={mobileTopStyle} className="relative flex min-h-0 min-w-0 flex-1 flex-col">
      <Transcript session={session} conversation={conversation} scroll={scroll} rows={rows} cards={cards} cardReserved={cardReserved} actions={actions}
        can={{ compose: canCompose, useModel: hasTextModel, openApp: canOpenApp, openConnectors: Boolean(canOpenConnectors && onOpenConnectorSettings) }}
        identity={identity} userColors={userColors} mobile={mobile} offline={Boolean(recovery.phase)} onboarding={onboarding} lastChat={rootChats[0]}
        running={Boolean(running)} outgoing={queue.outgoing} failures={queue.failures} retryFailed={retryFailed}
        retryBlocked={(submission) => Boolean(submission.goalReference && goalReferenceBlocked(submission.goalReference))}
        highlighted={target.highlightedReplySource} searchHighlight={searchHighlight}
        browserDetailID={selection.reference?.kind === "browser_run" ? selection.reference.id : undefined}
        openApproval={(id) => { if (session) select({ approval: { id, sessionID: session.id } }); }} keepComposerFocus={keepComposerFocus} onModelsUpdated={onModelsUpdated} />
      <FloatingAudio panel={scroll.scrollPanel} identity={identity} mobile={mobile} open={(id) => void locateMessageReference(id)} />
      <Composer composer={composer} dock={scroll.composerDock} session={session} sideChat={sideChat} mobile={mobile} historical={historical} assistant={identity.name}
        userColors={userColors} showJumpToLatest={scroll.showJumpToLatest} returnToLatest={returnToLatest} canSend={canSend} showStop={showStop}
        stopping={Boolean(stopping)} paused={Boolean(recovery.phase)} voiceCallActive={voiceCallActive} send={send} canSendSticker={canSendSticker} sendSticker={sendSticker} notify={toast.show} stop={() => void stopRunning()}
        onAttach={onAttach} onFocusChange={onFocusChange} onStickersChange={onStickersChange} keepComposerFocus={keepComposerFocus} notices={<>
    {(error || (!recovery.phase && canCompose && draft.trim() && !hasTextModel)) && (
        <div className="self-stretch"><Failure message={error || "服务未配置可用模型。"} /></div>
      )}
      {(locatingReference || referenceNotice) && (
        <p role="status" className="rounded-xl bg-card px-3 py-2 text-sm text-muted-foreground shadow">
          {locatingReference ? "正在读取原消息…" : referenceNotice}
        </p>
      )}
      {blockedGoalReference && goalReference && (
        <p role="status" className="text-sm text-muted-foreground">
          {term.goal}引用需要在主聊天发送。移除引用后可继续。
        </p>
      )}
        </>} />
      {toast.view}
      {mobile && <AddPanel open={composer.adding} onOpenChange={composer.setAdding} images={tray.canAddImage} videos={tray.canAddVideo} slots={tray.slots}
        addMedia={(files, video) => {
          tray.add(files, video);
          // The keyboard comes back so a caption can be typed while the pictures upload.
          if (files.length) input.current?.focus({ preventScroll: true });
        }}
        addText={(text) => {
          updateDraft(draftValue.current ? `${draftValue.current}\n\n${text}` : text);
          input.current?.focus({ preventScroll: true });
        }} notify={onNotice} />}
      <ChatDetails session={session} messages={messages} selection={selection} select={select} mobile={mobile} scrollPanel={scroll.scrollPanel}
        inventoryRevision={inventoryRevision} canReply={!historical && canCompose && hasTextModel && !recovery.isPaused()} replyToPicture={replyToPicture}
        refresh={refresh} deleteMessage={(id) => void performDelete(id)} onGoalConversation={onGoalConversation} executeIdea={executeIdea} editTask={(title) => {
          updateDraft([draftValue.current, `修改定时任务「${title}」：`].filter(Boolean).join("\n\n").slice(0, 32_000));
          requestAnimationFrame(() => input.current?.focus({ preventScroll: true }));
        }} />
    </section>
  );
}
