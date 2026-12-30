import type { Artifact, CardOf, Message, MessageCard, MessageQuote } from "@/client/api";
import { widgetParts, widgetText } from "./widget";

export type TimelineItem = { key: string; createdAt: string; day: string } & (
  | { message: Message }
  /** A reply not written yet, shown as typing dots. */
  | { typing: true }
);

type Block =
  | { kind: "text"; text: string }
  | { kind: "app"; reference: CardOf<"app"> }
  | { kind: "browser"; reference: CardOf<"browser_run"> }
  | { kind: "widget"; reference: CardOf<"widget"> }
  | { kind: "sticker"; reference: CardOf<"sticker"> }
  | { kind: "reference"; reference: MessageCard }
  | { kind: "attachment"; item: Artifact }
  | { kind: "choices"; items: Artifact[] }
  | { kind: "replies"; replies: NonNullable<Message["quickReplies"]> };

export type MessageCorners = { outer: string; cover: string };

const timestampInterval = 10 * 60 * 1000;

/** Pictures the assistant offers to pick from, shown together in one bubble. */
export function pictureChoices(message: Message): Artifact[] {
  return message.role === "assistant" ? message.attachments?.filter((item) => item.choice && item.status === "ready") ?? [] : [];
}

export const choiceText = (number: number) => `选第 ${number} 张`;

/** The picture picked last: a message that answers it with the words its card sends. */
export function pickedChoice(message: Message, answers: Pick<Message, "text" | "replyTo">[]) {
  const items = pictureChoices(message);
  if (!items.length) return undefined;
  for (const { text, replyTo } of [...answers].reverse()) {
    const quoted = replyTo?.messageId === message.id ? replyTo.artifactId : undefined;
    const item = quoted && items.find(({ id }) => id === quoted);
    if (item && text === choiceText(item.choice!.number)) return item.id;
  }
  return undefined;
}

function visibleCard(ref: MessageCard): MessageCard[] {
  if (ref.kind === "widget" || ref.kind === "sticker") return []; // widgetParts places them.
  if (ref.kind !== "link") return [ref];
  try {
    const address = new URL(ref.url);
    if ((address.protocol === "https:" || address.protocol === "http:") && !address.username && !address.password) {
      return [{ ...ref, title: address.origin }];
    }
  } catch { /* The message body still contains the user's original text. */ }
  return [];
}

function content(entry: TimelineItem, sessionID: string | undefined, canOpenApp: boolean) {
  const blocks: Block[] = [];
  const quotes: MessageQuote[] = [];
  if ("typing" in entry) {
    return { blocks: [{ kind: "text", text: "" }] as Block[], quotes, plainText: "", role: "assistant" };
  }
  const { message } = entry;
  const { role } = message;
  if (message.deleted) return { blocks, quotes, plainText: "", role };
  if (message.replyTo) {
    const { messageId, ...quoted } = message.replyTo;
    quotes.push({ kind: "message", id: messageId, ...quoted });
  }
  const refs = message.cards?.flatMap(visibleCard) ?? [];
  const parts = widgetParts(message, sessionID);
  const cards: Block[] = [], browsers: Block[] = [];
  for (const reference of refs) {
    if (role === "user") quotes.push(reference);
    else if (reference.kind === "app" && canOpenApp) blocks.push({ kind: "app", reference });
    else if (reference.kind === "browser_run" && sessionID) browsers.push({ kind: "browser", reference });
    else cards.push({ kind: "reference", reference });
  }
  const choices = sessionID ? pictureChoices(message) : [];
  if (choices.length) blocks.push({ kind: "choices", items: choices });
  for (const part of parts) {
    if (typeof part === "string") {
      if (part.trim()) blocks.push({ kind: "text", text: part });
    } else blocks.push(part.kind === "sticker" ? { kind: "sticker", reference: part } : { kind: "widget", reference: part });
  }
  blocks.push(...cards);
  if (sessionID) {
    for (const item of message.attachments ?? []) {
      if (!choices.includes(item)) blocks.push({ kind: "attachment", item });
    }
  }
  if (role === "assistant" && message.quickReplies?.options?.length) blocks.push({ kind: "replies", replies: message.quickReplies });
  blocks.push(...browsers);
  return { blocks, quotes, plainText: widgetText(parts), role };
}

function corners(own: boolean, above: boolean, below: boolean): MessageCorners {
  const top = above ? 6 : 20, bottom = below ? 6 : 20;
  // CSS order is top-left, top-right, bottom-right, bottom-left.
  const radii = own ? [20, top, bottom, 20] : [top, 20, 20, bottom];
  return { outer: radii.map(r => r + "px").join(" "), cover: radii.map(r => (r - 4) + "px").join(" ") };
}

/** Content with its own frame. It keeps full corners and a wider gap to its neighbours; plain bubbles sit close. */
function isCard(block: Block) {
  // Pictures, videos and audio show as themselves, whoever sent them; other files and deleted ones show by name.
  if (block.kind === "attachment") return !(block.item.status === "ready" && /^(image|video|audio)\//.test(block.item.mediaType ?? ""));
  if (block.kind === "reference" && ["alarm", "connector_connect", "model_setup"].includes(block.reference.kind)) return false;
  return block.kind !== "text" && block.kind !== "replies" && block.kind !== "choices";
}

/** Resolve visibility before grouping, including neighbours outside the virtual viewport. */
export function layoutMessages(entries: TimelineItem[], mobile: boolean, sessionID: string | undefined, canOpenApp: boolean) {
  const visible = entries.map(entry => ({ entry, ...content(entry, sessionID, canOpenApp) }))
    .filter(row => row.blocks.length || ("message" in row.entry && row.entry.message.deleted));
  const joins = (a: typeof visible[number] | undefined, b: typeof visible[number] | undefined) =>
    Boolean(a && b && a.entry.day && a.entry.day === b.entry.day && a.role === b.role && (a.role === "user" || a.role === "assistant")
      && a.blocks.length && b.blocks.length && !a.quotes.length && !b.quotes.length
      && Date.parse(b.entry.createdAt) - Date.parse(a.entry.createdAt) <= timestampInterval);
  return visible.map((row, i) => {
    const previous = visible[i - 1];
    const cards = row.blocks.map(block => isCard(block));
    const meets = (a: typeof row, b: typeof row) => isCard(a.blocks.at(-1)!) || isCard(b.blocks[0]);
    const above = joins(previous, row), below = joins(row, visible[i + 1]);
    const closeAbove = above && !meets(previous, row), closeBelow = below && !meets(row, visible[i + 1]);
    const { day, createdAt } = row.entry;
    const showTimestamp = Boolean(day && (previous?.entry.day !== day ||
      (mobile && Date.parse(createdAt) - Date.parse(previous.entry.createdAt) > timestampInterval)));
    const topSpacing = i === 0 || showTimestamp ? 0 : closeAbove ? 6 : row.role === previous.role ? 12 : 16;
    const blocks = row.blocks.map((block, index) => ({
      ...block, card: cards[index], corners: corners(row.role === "user",
        index > 0 ? !cards[index - 1] && !cards[index] : closeAbove,
        index < cards.length - 1 ? !cards[index] && !cards[index + 1] : closeBelow),
    }));
    return { ...row, blocks, topSpacing, showTimestamp, joinsNext: below };
  });
}

export type MessageLayout = ReturnType<typeof layoutMessages>[number];
