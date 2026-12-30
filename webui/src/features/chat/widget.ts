import type { CardOf, ChatWidget, Message, MessageCard, WidgetState } from "@/client/api";
import { stickerText } from "../stickers/sticker-text.ts";

export type ChatPart = string | CardOf<"widget" | "sticker">;

export function cardSummary(card: MessageCard) {
  return "summary" in card ? card.summary : undefined;
}

// Tokens alone are inert. Only the assistant message's own cards can authorize a placement, including on history
// replay; a page also has to belong to the current session. Stickers are shared, and one without a token follows the text.
export function widgetParts(message: Message, sessionID?: string): ChatPart[] {
  if (message.deleted) return [message.text];
  const stickers = message.cards?.filter((card) => card.kind === "sticker") ?? [];
  if (message.role !== "assistant") {
    // The service marks the user's sticker at the end of the text.
    if (!stickers.length) return [message.text];
    const text = stickers.reduce((rest, { id }) => rest.replaceAll(`[[sticker:${id}]]`, ""), message.text).trimEnd();
    return text ? [text, ...stickers] : stickers;
  }
  const cards = new Map<string, Exclude<ChatPart, string>>(stickers.map((ref) => [`sticker:${ref.id}`, ref]));
  if (sessionID && !message.inherited) for (const ref of message.cards?.slice(0, 4) ?? []) {
    if (ref.kind === "widget" && ref.sessionId === sessionID && !cards.has(`widget:${ref.id}`)) cards.set(`widget:${ref.id}`, ref);
  }
  if (!cards.size) return [message.text];
  const parts: ChatPart[] = [];
  const placed = new Set<ChatPart>();
  let start = 0, pending = "";
  for (const match of message.text.matchAll(/\[\[((?:widget|sticker):[0-9a-f]{32})\]\]/g)) {
    const ref = cards.get(match[1]);
    if (!ref) continue;
    pending += message.text.slice(start, match.index);
    start = match.index + match[0].length;
    if (placed.has(ref)) continue;
    placed.add(ref);
    if (pending) parts.push(pending);
    pending = "";
    parts.push(ref);
  }
  pending += message.text.slice(start);
  if (pending) parts.push(pending);
  return [...parts, ...stickers.filter((ref) => !placed.has(ref))];
}

export function widgetText(parts: ChatPart[]) {
  return parts.map(part => typeof part === "string" ? part : part.kind === "sticker" ? stickerText(part.title) : part.summary || part.title).join("");
}

export function widgetHeight(value: unknown) {
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? Math.min(4096, Math.ceil(value)) : undefined;
}

export function stateRequest(message: unknown): WidgetState["state"] | undefined {
  if (!message || typeof message !== "object" || !("type" in message) || message.type !== "chat-widget-state"
      || !("action" in message) || message.action !== "set_state" || !("state" in message)) return;
  const value = message.state;
  if (!value || typeof value !== "object" || Array.isArray(value)) return;
  try {
    const raw = JSON.stringify(value);
    if (raw.startsWith("{") && new TextEncoder().encode(raw).length <= 65536) return JSON.parse(raw);
  } catch { /* Reject cycles and non-JSON structured clones. */ }
}

type StateChannel = {
  signal?: AbortSignal;
  save: (next: WidgetState) => Promise<WidgetState>;
  read: () => Promise<WidgetState>;
  apply: (confirmed: WidgetState) => void;
  failed: () => void;
};

// Only the host owns the version. Serialize replacements and never echo an
// older acknowledgement over a newer local edit. Reread after a lost race.
export function stateWriter(version: number, channel: StateChannel) {
  let pending: WidgetState["state"] | undefined;
  let busy = false;
  let recovering = false;
  const write = async (value: WidgetState["state"]) => {
    if (recovering || channel.signal?.aborted) return;
    pending = value;
    if (busy) return;
    busy = true;
    try {
      while (pending) {
        const state = pending;
        pending = undefined;
        const saved = await channel.save({ state, stateVersion: version });
        if (channel.signal?.aborted) return;
        version = saved.stateVersion;
        if (!pending) channel.apply(saved);
      }
    } catch {
      if (channel.signal?.aborted) return;
      pending = undefined;
      recovering = true;
      try {
        const current = await channel.read();
        if (channel.signal?.aborted) return;
        version = current.stateVersion;
        channel.apply(current);
      } catch { if (!channel.signal?.aborted) channel.failed(); }
    } finally {
      busy = recovering = false;
    }
  };
  /** A newer state read from the service, unless an edit is on its way. */
  write.confirmed = (latest: WidgetState) => {
    if (busy || latest.stateVersion <= version) return;
    version = latest.stateVersion;
    channel.apply(latest);
  };
  return write;
}

/** Whether the chat is moving. Cards then leave a finger that lands on them to the chat, so a flick carries on. */
let scrolling = false;
const scrollWatchers = new Set<(scrolling: boolean) => void>();

export function setChatScrolling(next: boolean) {
  if (scrolling === next) return;
  scrolling = next;
  for (const watch of scrollWatchers) watch(next);
}

export function chatScrolling() {
  return scrolling;
}

export function watchChatScrolling(watch: (scrolling: boolean) => void) {
  scrollWatchers.add(watch);
  return () => { scrollWatchers.delete(watch); };
}

/** Safari runs the frames of a page inside a page at half speed. Its cards ask the chat for each frame instead. */
const frameTakers = new Set<() => void>();
let frame = 0;

export function takeFrames(take: () => void) {
  frameTakers.add(take);
  const step = () => {
    for (const next of frameTakers) next();
    frame = frameTakers.size ? requestAnimationFrame(step) : 0;
  };
  frame ||= requestAnimationFrame(step);
  return () => { frameTakers.delete(take); };
}

/** A card moves only while enough of it can be seen: a quarter of it, or a good part of the screen. */
export function cardInSight({ intersectionRatio, intersectionRect, rootBounds }: Pick<IntersectionObserverEntry, "intersectionRatio" | "intersectionRect" | "rootBounds">) {
  return intersectionRatio >= 0.25 || Boolean(rootBounds && intersectionRect.height >= rootBounds.height * 0.4);
}

/** Cards already shown on this page: one that comes back opens at once from its own copy. HTML never changes. */
const kept = new Map<string, ChatWidget>();

export function keptWidget(id: string) {
  return kept.get(id);
}

export function keepWidget(widget: ChatWidget) {
  kept.delete(widget.id);
  kept.set(widget.id, widget);
  const oldest = kept.keys().next().value;
  if (kept.size > 24 && oldest !== undefined) kept.delete(oldest);
}

export function keepWidgetState(id: string, { state, stateVersion }: WidgetState) {
  const widget = kept.get(id);
  if (widget && stateVersion >= widget.stateVersion) kept.set(id, { ...widget, state, stateVersion });
}

/** Heights outlive the page, so a card opens at its size and nothing under it moves. A narrower column has its own. */
const heightsKey = "sprout.widgetHeights.v1";
let heights: Map<string, number> | undefined;

function knownHeights() {
  if (heights) return heights;
  heights = new Map();
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(heightsKey) ?? "[]");
    if (Array.isArray(saved)) for (const entry of saved) {
      const height = Array.isArray(entry) && typeof entry[0] === "string" ? widgetHeight(entry[1]) : undefined;
      if (height) heights.set(entry[0], height);
    }
  } catch { /* Measure again. */ }
  return heights;
}

export function rememberedHeight(id: string, mobile: boolean) {
  return knownHeights().get(`${id}:${mobile ? "m" : "d"}`);
}

export function rememberHeight(id: string, mobile: boolean, height: number) {
  const all = knownHeights(), key = `${id}:${mobile ? "m" : "d"}`;
  if (all.get(key) === height) return;
  all.delete(key);
  all.set(key, height);
  try { localStorage.setItem(heightsKey, JSON.stringify([...all].slice(-200))); } catch { /* This page still knows it. */ }
}
