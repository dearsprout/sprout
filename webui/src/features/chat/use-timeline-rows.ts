import { useMemo } from "react";
import type { Artifact, Message, Session, Work } from "@/client/api";
import { isActiveWork } from "@/client/format";
import { layoutMessages } from "./message-layout";
import type { TimelineItem } from "./message-layout";
import { liveReplies } from "./reply-rows";
import type { ReplyRows } from "./reply-rows";
import { outgoingKey } from "./submission";
import type { Outgoing } from "./submission";

/** Stored messages, messages on their way and the typing dots as laid-out rows. */
export function useTimelineRows({ session, messages, visibleOutgoing, historical, replyRows, waiting, sessionWork, pendingWork, mobile, canOpenApp }: {
  session?: Session;
  messages: Message[];
  visibleOutgoing: Outgoing[];
  historical: boolean;
  replyRows: ReplyRows;
  /** The turn whose reply shows as typing dots. */
  waiting?: string;
  sessionWork: Work[];
  pendingWork: Work[];
  mobile: boolean;
  canOpenApp: boolean;
}) {
  return useMemo(() => {
    const active = [...sessionWork, ...pendingWork].filter((item) => isActiveWork(item.state)).map((item) => item.id);
    const rowOf = (message: Message) => replyRows.rows[message.id] ?? message.id;
    const liveTime = new Date().toISOString();
    const raw: TimelineItem[] = [
      ...messages.map((message) => ({
        key: rowOf(message),
        createdAt: message.createdAt,
        day: messageDay(message.createdAt),
        message,
      })),
      ...visibleOutgoing.map((item) => ({
        key: outgoingKey + item.id,
        createdAt: item.createdAt,
        day: messageDay(item.createdAt),
        message: { id: outgoingKey + item.id, seq: Number.MAX_SAFE_INTEGER, role: "user", text: item.text,
          replyTo: item.replyTo, cards: item.cards, createdAt: item.createdAt, inherited: false,
          attachments: item.media?.map(({ id, name, video, preview, size, duration }): Artifact => ({ id, name, ...size, durationMs: duration === undefined ? undefined : duration * 1000, path: name, size: 0, status: "ready",
            mediaType: video ? "video/mp4" : "image/jpeg", localPreview: preview ?? "" })) },
      })),
      // A separate history window ends before the live reply; it shows again with the latest messages.
      ...(historical ? [] : liveReplies(replyRows, active, waiting, new Set(messages.map(rowOf))))
        .map((key) => ({ key, createdAt: liveTime, day: messageDay(liveTime), typing: true as const })),
    ];

    return layoutMessages(raw, mobile, session?.id, canOpenApp).map(row => {
      const { entry } = row;
      // A message still on its way has no stored id to react to or delete.
      const localMessage = "message" in entry && !entry.key.startsWith(outgoingKey) && !entry.message.inherited;
      const hasReactionBadge = "message" in entry && !entry.message.deleted && Boolean(
        entry.message.role === "user"
          ? entry.message.reactions?.some(({ actor }) => actor === "assistant")
          : entry.message.reactions?.some(({ actor }) => actor === "user"),
      );
      return { ...row, localMessage, hasReactionBadge };
    });
  }, [messages, visibleOutgoing, historical, replyRows, waiting, sessionWork, pendingWork, mobile, session?.id, canOpenApp]);
}

export type TimelineRow = ReturnType<typeof useTimelineRows>[number];

function messageDay(value: string) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toDateString() === new Date().toDateString()
    ? "今天"
    : new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium" }).format(date);
}
