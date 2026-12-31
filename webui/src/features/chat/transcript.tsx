import { Component } from "react";
import type { ComponentProps, MouseEvent as ReactMouseEvent, ReactNode, RefObject } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api } from "@/client/api";
import type { CardOf, Identity, ServiceModelSettings, Session, Work } from "@/client/api";
import { Button } from "@/components/ui/button";
import { PendingApprovals } from "@/features/approvals/approvals";
import { useBrowserDark } from "@/lib/browser-theme";
import { localAvatarURL } from "@/features/identity/avatar-motion";
import { bubbleSurface } from "@/features/identity/bubble-colors";
import type { ResolvedBubbleColors } from "@/features/identity/portrait";
import type { OnboardingControl } from "@/features/onboarding/use-onboarding";
import { cn } from "@/lib/utils";
import { historyPageLimit } from "./anchored-history";
import { assistantBubbleColor } from "./bubble";
import { WidgetHeights } from "./chat-widget";
import { LiveReplyText } from "./live-reply";
import { pickedChoice } from "./message-layout";
import { readyFile } from "./message-media";
import { assistantBubbleWidth, MessageRow } from "./message-row";
import { OnboardingControls } from "@/features/onboarding/onboarding-controls";
import { outgoingKey } from "./submission";
import type { FailedSend, Outgoing, Submission } from "./submission";
import type { useConversation } from "./use-conversation";
import type { TimelineRow } from "./use-timeline-rows";
import type { useTranscriptScroll } from "./use-transcript-scroll";
import { term } from "@/lib/skin-theme";

type RowProps = ComponentProps<typeof MessageRow>;
/** Handlers every row shares; they keep their identity, so scrolling and typing leave the rows alone. */
export type RowActions = Required<Pick<RowProps, "onReact" | "onReply" | "onDelete" | "onChoose" | "onPickPicture" | "onFavorite" | "onAddSticker" | "onOpenApp" | "onOpenReference"
  | "onOpenConnectorSettings" | "keepComposerFocus" | "onMenuOpenChange" | "onDismissKeyboard" | "onOpenAttachment">>;

/** The scrolling message list with its status rows, failed sends, approvals and first-run controls. */
export function Transcript({ session, conversation, scroll, rows: preparedRows, cards, cardReserved, actions, can, identity, userColors, mobile,
  offline, onboarding, lastChat, running, outgoing, failures, retryFailed, retryBlocked, highlighted, searchHighlight,
  browserDetailID, openApproval, keepComposerFocus, onModelsUpdated }: {
  session?: Session;
  conversation: ReturnType<typeof useConversation>;
  scroll: ReturnType<typeof useTranscriptScroll>;
  rows: TimelineRow[];
  cards: CardOf<"widget">[];
  cardReserved: () => void;
  actions: RowActions;
  can: { compose: boolean; useModel: boolean; openApp: boolean; openConnectors: boolean };
  identity: Identity;
  userColors: ResolvedBubbleColors;
  mobile: boolean;
  offline: boolean;
  onboarding: OnboardingControl;
  lastChat?: Work;
  running: boolean;
  outgoing: Outgoing[];
  failures: FailedSend[];
  retryFailed: (submission: Submission) => void;
  retryBlocked: (submission: Submission) => boolean;
  highlighted?: string;
  searchHighlight: boolean;
  browserDetailID?: string;
  openApproval: (id: string) => void;
  keepComposerFocus: (event: ReactMouseEvent) => void;
  onModelsUpdated?: (snapshot: ServiceModelSettings) => void;
}) {
  const { messages, historical, hasMoreOlder, pagedOlder, loadingOlder, olderError, loadOlder, reactToMessage, deleteMessage } = conversation;
  const { scrollPanel, listContainer, virtualWindow, bindRowRef, onScroll, interruptMotion, release } = scroll;
  const browserDark = useBrowserDark();
  // Only the newest avatar in the conversation is the one in use; an older one has no other pictures left.
  const latestAvatarMessage = [...messages].reverse().find(({ cards }) => cards?.some(({ kind }) => kind === "avatar_share"))?.id;

  const workingVariant = identity.avatar.variants?.working;
  const workingPicture = workingVariant && localAvatarURL(workingVariant.image, workingVariant.revision, location.origin, "/api/v1/assistant/avatar/working/image");

  return (
    <div
      ref={scrollPanel}
      data-testid="sprout-chat-scroll"
      onScroll={(event) => onScroll(event.currentTarget)}
      onFocusCapture={(event) => {
        // Explicit message anchors are part of the reading position even before scrolling starts.
        if (event.target instanceof Element && event.target.matches("article[id^='message-']")) {
          release();
        }
      }}
      onWheel={interruptMotion}
      onPointerDown={interruptMotion}
      onKeyDown={interruptMotion}
      className="relative min-h-0 flex-1 overflow-y-auto overscroll-y-contain [overflow-anchor:none]"
    >
      <div
        role="log"
        aria-label="聊天消息"
        className={cn(
          "mx-auto flex min-h-full w-full max-w-3xl min-w-0 flex-col px-4 md:px-6",
          mobile
            ? "gap-3 pt-[calc(var(--top-inset)+var(--sprout-chat-header-offset,106px))]"
            : "gap-5 pt-[var(--sprout-chat-header-offset,72px)] pb-8",
        )}
      >
        {conversation.error && (
          <div className="flex flex-col items-start gap-2">
            <Failure message={conversation.error} />
            <Button type="button" variant="glass" size="sm" disabled={conversation.retrying} data-keep-composer-focused
              onMouseDown={keepComposerFocus} onClick={conversation.retry}>
              {conversation.retrying ? "正在读取对话" : "重试读取对话"}
            </Button>
          </div>
        )}
        {lastChat?.state === "failed" && lastChat.id !== onboarding.state?.workId && <Failure message={chatFailureMessage(lastChat.error)} />}
        {session && conversation.loading && !offline && <Loading page />}
        {session?.kind === "app" && !conversation.loading && !conversation.error && !offline && preparedRows.length === 0 && (
          <p className="self-center text-center text-sm text-muted-foreground">在这里和助理对话，也可以查看{term.app}文件。</p>
        )}
        <div className="flex h-10 shrink-0 items-center justify-center" data-testid="chat-history-status">
          {session?.archived && hasMoreOlder ? <p className="text-xs text-muted-foreground">恢复会话后可加载更早消息</p>
            : loadingOlder ? <p role="status" data-testid="chat-loading-older" className="text-xs text-muted-foreground">正在加载更早消息…</p>
            : olderError ? <div className="flex min-w-0 items-center gap-2">
              <p role="alert" className="truncate text-xs text-muted-foreground">暂时无法加载更早消息。</p>
              <Button type="button" variant="glass" size="sm" data-testid="chat-retry-older" data-keep-composer-focused
                onMouseDown={keepComposerFocus} onClick={() => void loadOlder(true, Boolean(session?.archived))}>重试</Button>
            </div>
            : !conversation.loading && !hasMoreOlder && (pagedOlder || messages.length >= historyPageLimit)
              ? <p role="status" data-testid="chat-history-exhausted" className="text-xs leading-4 text-muted-foreground">没有更多历史消息</p>
              : null}
        </div>
        <HeldHeight list={listContainer} rows={preparedRows} window={virtualWindow} />
        <div ref={listContainer} data-testid="chat-virtual-list" className={cn("flex w-full min-w-0 flex-col", !mobile && "@container/messages")}>
          {virtualWindow.segments.flatMap((segment) => {
            if (segment.kind === "spacer") {
              return <div key={segment.key} aria-hidden="true" data-slot="virtual-spacer" style={{ height: segment.height }} className="w-full shrink-0" />;
            }
            const items: ReactNode[] = [];
            for (let index = segment.start; index < segment.end; index++) {
              const row = preparedRows[index];
              if (!row) continue;
              const { entry, topSpacing, showTimestamp, localMessage } = row;
              items.push(
                <div
                  key={entry.key}
                  ref={(node) => bindRowRef(entry.key, node)}
                  data-timeline-key={entry.key}
                  style={topSpacing ? { paddingTop: topSpacing } : undefined}
                  className="flex w-full min-w-0 flex-col"
                >
                  {showTimestamp && (
                    <time
                      dateTime={entry.createdAt}
                      className={cn(
                        "self-center text-center text-xs leading-[16px] font-medium text-muted-foreground",
                        mobile ? "py-3" : index === 0 ? "pb-3" : "pt-4 pb-3",
                      )}
                    >
                      {mobile
                        ? new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false }).format(new Date(entry.createdAt))
                        : entry.day}
                    </time>
                  )}
                  {"message" in entry ? (
                    <MessageRow
                      message={entry.message}
                      mobile={mobile}
                      assistant={identity.name}
                      userColors={userColors}
                      layout={row}
                      revealKey={entry.key === entry.message.id ? undefined : entry.key}
                      scrollContainer={scrollPanel.current}
                      onMenuOpenChange={actions.onMenuOpenChange}
                      onDismissKeyboard={actions.onDismissKeyboard}
                      onReact={session && !session.archived && reactToMessage && entry.message.role === "assistant" && !entry.message.deleted && localMessage
                        ? actions.onReact : undefined}
                      onReply={session && can.compose && (entry.message.text.trim() || readyFile(entry.message) || entry.message.cards?.some(({ kind }) => kind !== "widget")) && !entry.key.startsWith(outgoingKey) ? actions.onReply : undefined}
                      onDelete={session && !session.archived && deleteMessage && (entry.message.role === "user" || entry.message.deliveryPart) && !entry.message.deleted && localMessage
                        ? actions.onDelete : undefined}
                      replyHighlighted={highlighted === entry.message.id}
                      searchHighlighted={searchHighlight && highlighted === entry.message.id}
                      onChoose={!historical && can.useModel ? actions.onChoose : undefined}
                      pickedPicture={pickedChoice(entry.message, [...messages, ...outgoing.filter(({ sessionID }) => sessionID === session?.id)])}
                      onPickPicture={session && can.compose && !historical && can.useModel && !entry.key.startsWith(outgoingKey)
                        ? actions.onPickPicture : undefined}
                      onFavorite={actions.onFavorite}
                      onAddSticker={actions.onAddSticker}
                      workingPicture={entry.message.id === latestAvatarMessage ? workingPicture : undefined}
                      avatarRevision={entry.message.id === latestAvatarMessage ? identity.avatar.revision : undefined}
                      sessionID={session?.id}
                      onOpenAttachment={actions.onOpenAttachment}
                      onOpenApp={can.openApp ? actions.onOpenApp : undefined}
                      onOpenReference={actions.onOpenReference}
                      onOpenConnectorSettings={can.openConnectors ? actions.onOpenConnectorSettings : undefined}
                      keepComposerFocus={actions.keepComposerFocus}
                      browserDetailID={browserDetailID}
                    />
                  ) : (
                    // The same box as the stored reply (MessageRow), so the swap when it completes moves nothing.
                    <div className="relative flex w-full min-w-0 items-center justify-start">
                      <div
                        aria-label={`${identity.name} 的回复`}
                        aria-busy="true"
                        style={{ backgroundColor: assistantBubbleColor(mobile, browserDark), borderRadius: row.blocks[0].corners.outer }}
                        className={cn(
                          "relative w-fit min-h-11 min-w-0 px-[15px] py-[11px] text-base whitespace-pre-wrap wrap-anywhere",
                          mobile
                            ? "max-w-[calc(100%-21px)] text-lg"
                            : "max-w-[min(80%,612px)]",
                        )}
                      >
                        <LiveReplyText rowKey={entry.key} text="" />
                      </div>
                    </div>
                  )}
                </div>,
              );
            }
            // Rows are siblings under their own keys. Any wrapper keyed by the slice would rebuild all of them on scroll.
            return items;
          })}
        </div>
        {session && <div aria-hidden="true" inert className="invisible h-0 shrink-0 overflow-hidden">
          <div className={assistantBubbleWidth(mobile)}>
            <WidgetHeights key={`${session.id}:${mobile}`} sessionID={session.id} cards={cards} mobile={mobile} onReserved={cardReserved} />
          </div>
        </div>}
        {failures.filter((failure) => !failure.connection).map(({ submission, error: reason }) => (
          <div key={submission.id} className="flex max-w-[85%] flex-col items-end gap-1 self-end">
            {submission.media && <span role="img" aria-label={`${submission.media.length} 个附件`} className="flex flex-wrap justify-end gap-1">
              {submission.media.map((item) => <img key={item.id} src={item.preview} alt="" className="size-[84px] rounded-xl bg-[#a4a4a8] object-cover dark:bg-[#4a4a4e]" />)}
            </span>}
            {submission.sticker && <img src={api.stickerURL(submission.sticker.id)} alt={submission.sticker.title} className="max-h-[84px] max-w-[84px] rounded-lg" />}
            {submission.text && <p
              style={bubbleSurface(userColors)}
              className="max-w-full wrap-anywhere rounded-2xl px-4 py-2 whitespace-pre-wrap"
            >
              {submission.text}
            </p>}
            <Failure message={reason} />
            <Button type="button" variant="link" size="sm"
              disabled={historical || retryBlocked(submission)} data-keep-composer-focused
              onMouseDown={(event) => { if (mobile && event.button === 0) event.preventDefault(); }}
              onClick={() => retryFailed(submission)}>重新发送</Button>
          </div>
        ))}
        {session && <PendingApprovals sessionID={session.id} mobile={mobile} assistantName={identity.name || "Sprout"} open={openApproval} />}
        {!running && !historical && <OnboardingControls onboarding={onboarding} assistant={identity.name || "Sprout"} mobile={mobile} keepFocus={keepComposerFocus} onModelsUpdated={onModelsUpdated} />}
        {/* Phones: messages scroll behind the floating composer and tab bar; the last one stops 20 px above them. */}
        {mobile && <div aria-hidden="true" className="-mt-3 h-[calc(var(--sprout-composer-dock,150px)+20px)] shrink-0" />}
      </div>
    </div>
  );
}

/**
 * Holds the list's height while its rows are exchanged. The list is a query container, and WebKit lays such a container
 * out once before the new rows have boxes; without this the chat is short for that pass and its scroll position is lost.
 */
class HeldHeight extends Component<{ list: RefObject<HTMLElement | null>; rows: unknown; window: unknown }> {
  getSnapshotBeforeUpdate() {
    const { current } = this.props.list;
    if (current) current.style.minHeight = `${current.offsetHeight}px`;
    return null;
  }

  componentDidUpdate() {
    const { current } = this.props.list;
    // The short pass is part of this layout; the rows are in place after it.
    if (current?.offsetHeight) current.style.removeProperty("min-height");
  }

  render() {
    return null;
  }
}

function chatFailureMessage(error?: string) {
  switch (error?.split("; ", 1)[0]) {
    case "chat stream reported an upstream error":
    case "responses stream reported an upstream error":
    case "responses stream did not complete":
      return "回复中断，请再发一条消息继续。";
    default:
      return error || "本轮执行失败";
  }
}
