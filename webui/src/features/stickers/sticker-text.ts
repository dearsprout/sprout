import type { Message } from "@/client/api";

/** The words that stand for a sticker where only text fits; the service writes the same. */
export const stickerText = (title: string) => title ? `[表情包] ${title}` : "[表情包]";

/** The text of a message with its stickers named in place. */
export function namedStickers({ text, cards }: Message) {
  return cards?.reduce((rest, { kind, id, title }) => kind === "sticker" ? rest.replaceAll(`[[sticker:${id}]]`, stickerText(title)) : rest, text) ?? text;
}
