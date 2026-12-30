/** The long side of a sticker in the chat (iOS `StickerView.side`), well below an ordinary picture's. */
export const stickerSide = 132;

/** A small drawing grows to at most twice its size. */
export function stickerSize({ width = 0, height = 0 }: { width?: number; height?: number }) {
  if (width <= 0 || height <= 0) return { width: stickerSide, height: stickerSide };
  const scale = Math.min(2, stickerSide / Math.max(width, height));
  return { width: Math.max(32, Math.round(width * scale)), height: Math.max(32, Math.round(height * scale)) };
}
