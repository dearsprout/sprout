import type { Artifact, Message } from "@/client/api";

/** The pictures and videos of the loaded messages, oldest first, each once. */
export function conversationMedia(messages: Message[]) {
  const items = messages.flatMap((message) => message.deleted ? [] : message.attachments ?? [])
    .filter((item) => item.status === "ready" && item.localPreview === undefined && (item.mediaType.startsWith("image/") || item.mediaType === "video/mp4"));
  return [...new Map(items.map((item) => [item.id, item])).values()];
}

/** The first file of the message that can be opened. */
export function readyFile(message: Message) {
  return message.attachments?.find((item) => item.status === "ready" && item.localPreview === undefined);
}

export const isPicture = (item: Artifact) => item.mediaType.startsWith("image/") || item.mediaType === "video/mp4";

/** How an answer to it names it. */
export function quoteName(item: Artifact) {
  if (item.mediaType.startsWith("image/")) return "[图片]";
  if (item.mediaType === "video/mp4") return "[视频]";
  return `${item.mediaType.startsWith("audio/") ? "[音频]" : "[文件]"} ${item.name}`;
}
