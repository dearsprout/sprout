import { APIError } from "@/client/api";
import { stickerText } from "@/features/stickers/sticker-text";
import type { GoalCategory, GoalIntent, GoalReferenceTarget, ImagePoint, MessageCard, ReplyTo } from "@/client/api";
import { errorMessage } from "@/client/format";
import type { ComposerAttachment } from "./composer-attachments";
import type { SentSticker } from "../stickers/stickers";
import { term } from "@/lib/skin-theme";

/** `image`: the answer is about one picture of that message, or numbered spots on it. */
export type DraftMessageReply = { sessionID: string; id: string; summary: string; fromUser: boolean; image?: { artifactId: string; points?: ImagePoint[]; times?: number[] }; widgetId?: string; stickerId?: string };

export type DraftGoalReference = GoalReferenceTarget & { targetSessionId: string; title: string; summary?: string; intent?: GoalIntent };

export type DraftReferences = { feedPost?: MessageCard; messageReply?: DraftMessageReply; goalReference?: DraftGoalReference };

export type CachedChatDraft = { text: string; references: DraftReferences };

export type ChatDraftSeed = { text: string; focus?: boolean; targetSessionID?: string; feedPost?: MessageCard; goalReference?: DraftGoalReference };

export type Submission = DraftReferences & { id: string; text: string; model?: string; goalCategory?: GoalCategory; feedPostId?: string; media?: ComposerAttachment[]; sticker?: SentSticker };

/**
 * A sent message shown from the tap until its stored copy arrives, as iOS `OutgoingMessage`: the first user message
 * stored after `after` (the newest seq when it was sent) is that copy.
 */
export type Outgoing = { id: string; sessionID?: string; text: string; replyTo?: ReplyTo; cards: MessageCard[]; media?: ComposerAttachment[]; createdAt: string; after: number };

export const outgoingKey = "outgoing:";

export type FailedSend = { submission: Submission; error: string; connection?: boolean };

export function sameReply(left?: DraftMessageReply, right?: DraftMessageReply) {
  return left?.id === right?.id && left?.widgetId === right?.widgetId && left?.stickerId === right?.stickerId && JSON.stringify(left?.image) === JSON.stringify(right?.image);
}

export function sameGoalReference(left?: DraftGoalReference, right?: DraftGoalReference) {
  return left?.sessionId === right?.sessionId && left?.goalId === right?.goalId
    && left?.targetSessionId === right?.targetSessionId && left?.intent === right?.intent;
}

/** What a message on its way shows above its bubble and in it, as its stored copy will. */
export function outgoingContent({ feedPost, messageReply, goalReference, sticker }: DraftReferences & Pick<Submission, "sticker">) {
  const cards: MessageCard[] = feedPost ? [feedPost] : [];
  if (goalReference) cards.push({ kind: "goal", id: goalReference.goalId, sessionId: goalReference.sessionId,
    title: goalReference.title, summary: goalReference.summary });
  if (sticker) cards.push({ ...sticker, kind: "sticker", summary: stickerText(sticker.title) });
  const replyTo: ReplyTo | undefined = messageReply && { ...replyInput(messageReply), summary: messageReply.summary,
    title: messageReply.fromUser ? "你的消息" : "助理的消息" };
  return { replyTo, cards };
}

export function replyInput({ id, image, widgetId, stickerId }: DraftMessageReply) {
  return { messageId: id, ...image, widgetId, stickerId };
}

export function submissionFailure(failure: unknown) {
  if (failure instanceof APIError) {
    switch (failure.code) {
      case "reply_source_not_found": return "原消息已不可用。可以移除引用后发送正文，或重试。";
      case "sticker_not_found": return "这个表情包已经删除。";
      case "goal_reference_not_found": return `原${term.goal}已不可用。可以移除引用后发送正文，或重试。`;
    }
  }
  return errorMessage(failure);
}
