import type { Message } from "@/client/api";
import { stickerSize } from "../stickers/sticker-size.ts";

export const defaultOverscanPx = 640;
export const defaultMinOverscanCount = 6;

/** iOS `ChatMediaBubble.videoSize`: a video keeps its proportions within 286 x 428 px. */
export function videoBubbleSize({ width = 0, height = 0 }: { width?: number; height?: number }) {
  if (!(width > 0 && height > 0)) return { width: 218, height: 218 };
  const scale = Math.min(286 / width, 428 / height);
  return { width: Math.max(120, Math.round(width * scale)), height: Math.max(120, Math.round(height * scale)) };
}

export interface VirtualLayout {
  readonly count: number;
  readonly offsets: Float64Array;
  readonly heights: Float64Array;
  readonly totalHeight: number;
}

export type VirtualSegment =
  | { readonly kind: "spacer"; readonly key: string; readonly height: number }
  | { readonly kind: "items"; readonly start: number; readonly end: number };

export interface VirtualWindow {
  readonly startIndex: number;
  readonly endIndex: number;
  readonly renderedIndices: number[];
  readonly segments: VirtualSegment[];
  readonly totalHeight: number;
}

export interface ViewportAnchor {
  readonly key: string;
  readonly offsetFromViewportTop: number;
}

/** Builds O(1) prefix-sum offsets for variable-height rows. */
export function buildVirtualLayout(heights: ArrayLike<number>): VirtualLayout {
  const count = heights.length;
  const offsets = new Float64Array(count + 1);
  const safeHeights = new Float64Array(count);
  let sum = 0;
  for (let i = 0; i < count; i++) {
    const h = Math.max(1, Number.isFinite(heights[i]) ? heights[i] : 56);
    safeHeights[i] = h;
    offsets[i] = sum;
    sum += h;
  }
  offsets[count] = sum;
  return { count, offsets, heights: safeHeights, totalHeight: sum };
}

/** Binary search: returns the first item index whose bottom (`offsets[i + 1]`) is strictly greater than `y`. */
export function findIndexAtOffset(layout: VirtualLayout, y: number): number {
  const { count, offsets } = layout;
  if (count === 0) return 0;
  if (y <= 0) return 0;
  if (y >= offsets[count]) return count - 1;
  let low = 0;
  let high = count - 1;
  while (low < high) {
    const mid = (low + high) >>> 1;
    if (offsets[mid + 1] <= y) low = mid + 1;
    else high = mid;
  }
  return low;
}

/**
 * Computes the bounded slice of timeline rows to mount around the scroll viewport,
 * plus any out-of-range pinned keys (e.g. an active long-press menu bubble or a reveal target)
 * kept mounted in exact document order with spacer blocks around them.
 */
export function computeVirtualWindow(
  layout: VirtualLayout,
  keys: readonly string[],
  {
    scrollTop,
    listOffsetTop = 0,
    viewportHeight,
    overscanPx = defaultOverscanPx,
    minOverscanCount = defaultMinOverscanCount,
    pinnedKeys,
  }: {
    scrollTop: number;
    listOffsetTop?: number;
    viewportHeight: number;
    overscanPx?: number;
    minOverscanCount?: number;
    pinnedKeys?: ReadonlySet<string>;
  },
): VirtualWindow {
  const { count, offsets, totalHeight } = layout;
  if (count === 0) {
    return { startIndex: 0, endIndex: 0, renderedIndices: [], segments: [], totalHeight: 0 };
  }

  const safeViewport = Math.max(1, viewportHeight || 640);
  const relTop = Math.max(0, scrollTop - listOffsetTop);
  const relBottom = relTop + safeViewport;

  const firstVisible = findIndexAtOffset(layout, Math.max(0, relTop - overscanPx));
  const lastVisible = findIndexAtOffset(layout, Math.max(0, relBottom + overscanPx));

  const startIndex = Math.max(0, Math.min(firstVisible, findIndexAtOffset(layout, relTop) - minOverscanCount));
  const endIndex = Math.min(count, Math.max(lastVisible + 1, findIndexAtOffset(layout, relBottom) + 1 + minOverscanCount));

  const extraIndices: number[] = [];
  if (pinnedKeys && pinnedKeys.size > 0) {
    for (let i = 0; i < count; i++) {
      if ((i < startIndex || i >= endIndex) && pinnedKeys.has(keys[i])) {
        extraIndices.push(i);
      }
    }
  }

  const segments: VirtualSegment[] = [];
  const renderedIndices: number[] = [];

  // Build ordered ranges combining pinned singletons and `[startIndex, endIndex)`.
  const ranges: Array<[number, number]> = [];
  for (const idx of extraIndices) {
    if (idx < startIndex) ranges.push([idx, idx + 1]);
  }
  if (startIndex < endIndex) ranges.push([startIndex, endIndex]);
  for (const idx of extraIndices) {
    if (idx >= endIndex) ranges.push([idx, idx + 1]);
  }

  // Merge adjacent ranges if a pinned item sits right next to `[startIndex, endIndex)`.
  const merged: Array<[number, number]> = [];
  for (const [s, e] of ranges) {
    const prev = merged[merged.length - 1];
    if (prev && prev[1] >= s) prev[1] = Math.max(prev[1], e);
    else merged.push([s, e]);
  }

  let cursor = 0;
  for (const [s, e] of merged) {
    if (s > cursor) {
      const spacerHeight = offsets[s] - offsets[cursor];
      if (spacerHeight > 0) {
        segments.push({ kind: "spacer", key: `spacer:${cursor}:${s}`, height: spacerHeight });
      }
    }
    segments.push({ kind: "items", start: s, end: e });
    for (let i = s; i < e; i++) renderedIndices.push(i);
    cursor = e;
  }
  if (cursor < count) {
    const tailHeight = offsets[count] - offsets[cursor];
    if (tailHeight > 0) {
      segments.push({ kind: "spacer", key: `spacer:${cursor}:${count}`, height: tailHeight });
    }
  }

  return { startIndex, endIndex, renderedIndices, segments, totalHeight };
}

/** Captures the first visible row in the viewport and its exact pixel offset from the viewport top. */
export function captureViewportAnchor(
  layout: VirtualLayout,
  keys: readonly string[],
  scrollTop: number,
  listOffsetTop = 0,
): ViewportAnchor | undefined {
  if (layout.count === 0 || keys.length === 0) return undefined;
  const relTop = Math.max(0, scrollTop - listOffsetTop);
  const index = findIndexAtOffset(layout, relTop);
  const key = keys[index];
  if (!key) return undefined;
  const itemTopInPanel = listOffsetTop + layout.offsets[index];
  return { key, offsetFromViewportTop: itemTopInPanel - scrollTop };
}

/** Computes the exact `scrollTop` that restores `anchor.key` to `anchor.offsetFromViewportTop` after prepend. */
export function restoreViewportAnchor(
  layout: VirtualLayout,
  keyToIndex: ReadonlyMap<string, number>,
  anchor: ViewportAnchor,
  listOffsetTop = 0,
): number | undefined {
  const index = keyToIndex.get(anchor.key);
  if (index === undefined || index < 0 || index >= layout.count) return undefined;
  return Math.max(0, listOffsetTop + layout.offsets[index] - anchor.offsetFromViewportTop);
}

/** Estimates a row's height before DOM measurement so scrollbar and initial windowing stay smooth. */
export function estimateMessageRowHeight({
  message,
  containerWidth,
  mobile,
  topSpacing,
  hasTimestamp,
  hasReactionBadge,
  pageHeight,
}: {
  message?: Message;
  containerWidth: number;
  mobile: boolean;
  topSpacing: number;
  hasTimestamp: boolean;
  hasReactionBadge: boolean;
  /** What a page in the message measured last time. */
  pageHeight?: (id: string) => number | undefined;
}): number {
  let height = topSpacing;
  if (hasTimestamp) height += mobile ? 40 : 36;
  if (message?.deleted) return height + 36;

  const pages = message?.cards?.filter((ref) => ref.kind === "widget" && message.text.includes(ref.id)) ?? [];
  const stickers = message?.cards?.filter((ref) => ref.kind === "sticker") ?? [];
  const text = [...pages, ...stickers].reduce((rest, { kind, id }) => rest.replaceAll(`[[${kind}:${id}]]`, "\n").trim(), message?.text ?? "");
  const own = message?.role === "user";
  const safeWidth = Math.max(240, containerWidth || (mobile ? 360 : 720));
  const bubbleMaxRatio = own ? 0.82 : mobile ? 0.94 : 0.85;
  const maxBubbleWidth = own ? Math.min(safeWidth * bubbleMaxRatio, 520) : safeWidth * bubbleMaxRatio;
  const textInnerWidth = Math.max(120, maxBubbleWidth - 30);
  const charWidth = mobile ? 16.5 : 15.5;
  const charsPerLine = Math.max(8, Math.floor(textInnerWidth / charWidth));

  let lines = 0;
  if (text) {
    for (const paragraph of text.split("\n")) {
      const length = Array.from(paragraph).length;
      lines += Math.max(1, Math.ceil(length / charsPerLine));
    }
  } else {
    lines = 1;
  }

  if (text || !pages.length && !stickers.length) height += Math.max(44, lines * 22 + 22);
  for (const page of pages) height += (pageHeight?.(page.id) ?? 240) + 5;

  for (const sticker of stickers) height += stickerSize(sticker).height + 5;

  const cards = message?.cards?.filter((ref) => ref.kind !== "widget" && ref.kind !== "sticker");
  if (cards?.length) {
    for (const ref of cards) {
      height += ref.kind === "browser_run" ? 210 : ref.kind === "avatar_share" ? 360 : ref.kind === "skin" ? 270 : ref.kind === "alarm" ? 127 : ref.kind === "connector_connect" || ref.kind === "model_setup" ? 124 : 64;
    }
    height += 12;
  }
  if (message?.attachments?.length) {
    const choices = message.attachments.filter((item) => item.choice);
    if (choices.length) height += choices.length === 1 ? 372 : Math.ceil(choices.length / 2) * 184 + 12;
    for (const item of message.attachments) {
      if (choices.includes(item)) continue;
      const media = (item.mediaType.startsWith("image/") || item.mediaType === "video/mp4") && item.status === "ready";
      height += item.mediaType.startsWith("audio/") && item.status === "ready" ? 64 : !media ? 52 : item.mediaType === "video/mp4" ? videoBubbleSize(item).height + 2 : 220;
    }
    height += 12;
  }
  if (message?.quickReplies?.options?.length && message.role === "assistant") {
    height += message.quickReplies.options.length * 52 + 12;
  }
  if (hasReactionBadge) height += 16;
  return height;
}
