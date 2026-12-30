import { useEffect } from "react";
import { api } from "@/client/api";
import type { CardOf } from "@/client/api";
import { expectSticker } from "./stickers";
import { stickerSize } from "./sticker-size";

/** A sticker in the chat: small, without a bubble, and nothing opens on a tap. Its menu is the message's. */
export function StickerMessage({ reference, menuOpen }: { reference: CardOf<"sticker">; menuOpen: boolean }) {
  const size = stickerSize(reference);
  useEffect(() => expectSticker(reference.id), [reference.id]);
  // The menu raises the inner element; the outer one keeps its room.
  return <div data-card="" style={{ width: size.width }} className="max-w-full">
    <div data-sticker={reference.id} data-message-menu-open={menuOpen ? "" : undefined} tabIndex={-1} style={size}
      className="outline-none motion-safe:transition-transform motion-safe:duration-200">
      <img src={api.stickerURL(reference.id)} alt={`表情包：${reference.title}`} {...size} draggable={false} decoding="async"
        className="block size-full rounded-[16px] object-contain select-none motion-safe:animate-[sprout-fade-in_200ms_ease-out]" />
    </div>
  </div>;
}
