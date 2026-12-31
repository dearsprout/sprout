import type { Message, VoiceMessageMetadata } from "@/client/api";

export const historyPageLimit = 200;

/**
 * A history window read with `?around=<messageID>` to reach a message that is
 * older than the latest window. When it overlaps the latest window the two are
 * shown as one transcript; otherwise the window is shown alone until the reader
 * returns to the latest messages, so no gap is presented as continuous history.
 */
export type AnchoredHistory = {
  sessionID: string;
  messageID: string;
  messages: Message[];
  contiguous: boolean;
};

function redactMessage(message: Message): Message {
  return {
    ...message,
    deleted: true,
    text: "",
    voice: undefined,
    replyTo: undefined,
    cards: undefined,
    attachments: undefined,
    quickReplies: undefined,
    reactions: undefined,
  };
}

/** Deletion is monotonic: an older snapshot must never restore the removed content. */
export function redactMessages(messages: readonly Message[], deleted: ReadonlySet<string>): Message[] {
  if (!deleted.size) return [...messages];
  return messages.map((message) => deleted.has(message.id) ? redactMessage(message) : message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function parseVoiceMetadata(value: unknown): VoiceMessageMetadata | undefined {
  if (!isPlainObject(value)) return undefined;
  const { callId, status, revision } = value;
  if (typeof callId !== "string" || !callId) return undefined;
  if (typeof status !== "string" || !status) return undefined;
  if (typeof revision !== "number" || !Number.isSafeInteger(revision) || revision < 0) return undefined;
  return { callId, status, revision };
}

/** The message in a `message.created` or `message.updated` event, or undefined when it is malformed. */
export function parseEventMessage(data: unknown): Message | undefined {
  if (!isPlainObject(data)) return undefined;
  const { id, seq, role, text, createdAt, inherited, deleted, voice } = data;
  if (typeof id !== "string" || !id) return undefined;
  if (typeof seq !== "number" || !Number.isSafeInteger(seq) || seq < 0) return undefined;
  if (typeof role !== "string" || !role) return undefined;
  if (typeof text !== "string") return undefined;
  if (typeof createdAt !== "string") return undefined;
  const parsedVoice = parseVoiceMetadata(voice);
  if (voice !== undefined && !parsedVoice) return undefined;
  const parsed: Message = {
    id,
    seq,
    role,
    text,
    createdAt,
    inherited: inherited === true,
  };
  if (data.deliveryPart === true) parsed.deliveryPart = true;
  if (parsedVoice) parsed.voice = parsedVoice;
  if (typeof deleted === "boolean") parsed.deleted = deleted;
  if (Array.isArray(data.reactions)) parsed.reactions = data.reactions as Message["reactions"];
  if (isPlainObject(data.replyTo)) parsed.replyTo = data.replyTo as unknown as Message["replyTo"];
  if (Array.isArray(data.cards)) parsed.cards = data.cards as Message["cards"];
  if (Array.isArray(data.attachments)) parsed.attachments = data.attachments as Message["attachments"];
  if (isPlainObject(data.quickReplies) && Array.isArray(data.quickReplies.options)) {
    parsed.quickReplies = data.quickReplies as Message["quickReplies"];
  }
  return parsed;
}

/**
 * Merges two versions of the same message ID.
 * - Deletion is monotonic: a deleted message is never resurrected.
 * - Voice transcript updates replace full text only for strictly higher `voice.revision`,
 *   keeping the original `Message.seq` ordering intact.
 * - Older snapshots or plain updates never roll back a newer `voice.revision` or drop `voice`.
 */
export function mergeMessageRecord(
  existing: Message | undefined,
  incoming: Message,
  source: "snapshot" | "voice_transcript",
): Message {
  if (!existing) return incoming;
  if (existing.deleted || incoming.deleted) return redactMessage({ ...existing, seq: existing.seq });

  const existingVoice = existing.voice;
  const incomingVoice = incoming.voice;

  if (existingVoice && !incomingVoice) {
    if (source === "voice_transcript") return existing;
    return { ...incoming, seq: existing.seq, text: existing.text, voice: existingVoice };
  }

  if (existingVoice && incomingVoice) {
    if (incomingVoice.revision < existingVoice.revision) {
      if (source === "voice_transcript") return existing;
      return { ...incoming, seq: existing.seq, text: existing.text, voice: existingVoice };
    }
    if (incomingVoice.revision === existingVoice.revision) {
      if (source === "voice_transcript") return existing;
      return { ...incoming, seq: existing.seq };
    }
    if (source === "voice_transcript") {
      return {
        ...existing,
        ...incoming,
        seq: existing.seq,
        reactions: incoming.reactions ?? existing.reactions,
        replyTo: incoming.replyTo ?? existing.replyTo,
        cards: incoming.cards ?? existing.cards,
        attachments: incoming.attachments ?? existing.attachments,
        quickReplies: incoming.quickReplies ?? existing.quickReplies,
        inherited: incoming.inherited ?? existing.inherited,
      };
    }
    return { ...incoming, seq: existing.seq };
  }

  if (!existingVoice && incomingVoice) {
    if (source === "voice_transcript") {
      return {
        ...existing,
        ...incoming,
        seq: existing.seq,
        reactions: incoming.reactions ?? existing.reactions,
        replyTo: incoming.replyTo ?? existing.replyTo,
        cards: incoming.cards ?? existing.cards,
        attachments: incoming.attachments ?? existing.attachments,
        quickReplies: incoming.quickReplies ?? existing.quickReplies,
        inherited: incoming.inherited ?? existing.inherited,
      };
    }
    return { ...incoming, seq: existing.seq };
  }

  return incoming;
}

/** Upserts a call's transcript message by stable ID without changing order or resurrecting deletions. */
export function upsertVoiceTranscript(
  messages: readonly Message[],
  incoming: Message,
  deleted: ReadonlySet<string>,
  { allowInsertBelowOldest = true, insertIfMissing = true }: { allowInsertBelowOldest?: boolean; insertIfMissing?: boolean } = {},
): Message[] {
  const index = messages.findIndex((item) => item.id === incoming.id);
  if (deleted.has(incoming.id) || incoming.deleted) {
    if (index < 0) return messages as Message[];
    const current = messages[index];
    if (current.deleted && !current.voice && !current.text) return messages as Message[];
    const next = [...messages];
    next[index] = redactMessage(current);
    return next;
  }
  if (index >= 0) {
    const merged = mergeMessageRecord(messages[index], incoming, "voice_transcript");
    if (merged === messages[index]) return messages as Message[];
    const next = [...messages];
    next[index] = merged;
    return next;
  }
  if (!insertIfMissing) return messages as Message[];
  if (!allowInsertBelowOldest && messages.length > 0) {
    const oldestSeq = messages.reduce((min, item) => Math.min(min, item.seq), messages[0].seq);
    if (incoming.seq < oldestSeq) return messages as Message[];
  }
  return bySeq([...messages, incoming]);
}

/**
 * Reconciles a `GET /messages` snapshot with live in-memory messages for the same session.
 * Never rolls back a newer `voice.revision`, never revives deleted messages, and optionally
 * preserves live voice messages appended while the HTTP read was in flight.
 */
export function mergeSnapshotWithLive(
  previous: readonly Message[],
  snapshot: readonly Message[],
  deleted: ReadonlySet<string>,
  preserveNewerVoiceTail = false,
): Message[] {
  const previousByID = new Map(previous.map((item) => [item.id, item]));
  /** A message without changes keeps its object, so a repeated read renders nothing again. */
  const unchanged = (prev: Message | undefined, next: Message) => prev && JSON.stringify(prev) === JSON.stringify(next) ? prev : next;
  const merged = new Map<string, Message>();
  let maxSnapshotSeq = 0;
  for (const item of snapshot) {
    if (item.seq > maxSnapshotSeq) maxSnapshotSeq = item.seq;
    const prev = previousByID.get(item.id);
    const next = mergeMessageRecord(prev, item, "snapshot");
    merged.set(item.id, unchanged(prev, deleted.has(item.id) ? redactMessage(next) : next));
  }
  if (preserveNewerVoiceTail) {
    for (const item of previous) {
      if (item.voice && !merged.has(item.id) && !item.deleted && !deleted.has(item.id) && item.seq > maxSnapshotSeq) {
        merged.set(item.id, item);
      }
    }
  }
  const next = bySeq([...merged.values()]);
  return next.length === previous.length && next.every((item, index) => item === previous[index]) ? previous as Message[] : next;
}

/**
 * Where the event stream starts after a history read. The service replays everything newer, so it starts just before
 * the last three user messages: far enough back to know a turn that is still running.
 */
export function replayStart(messages: readonly Message[]) {
  const users = messages.filter((message) => message.role === "user");
  if (users.length >= 3) return Math.max(0, users[users.length - 3].seq - 1);
  return messages.length >= historyPageLimit ? Math.max(0, messages[0].seq - 1) : 0;
}

export function anchorHistory(sessionID: string, messageID: string, latest: Message[], window: Message[]): AnchoredHistory | undefined {
  if (!window.some((message) => message.id === messageID)) return undefined;
  const messages = bySeq(window);
  return { sessionID, messageID, messages, contiguous: overlaps(latest, messages) };
}

/** The transcript to render for one session. */
export function displayedHistory(latest: Message[], anchor?: AnchoredHistory) {
  if (!anchor) return latest;
  if (!anchor.contiguous) return anchor.messages;
  return mergeMessagesBySeq(anchor.messages, latest);
}

/** Applies a local change to the anchored copy as well, so it does not hide a newer state. */
export function updateAnchored(anchor: AnchoredHistory | undefined, update: (message: Message) => Message) {
  return anchor && { ...anchor, messages: anchor.messages.map(update) };
}

/**
 * Number of older rows `MessagesAround(limit)` is guaranteed to include when at least that many
 * older visible messages exist in the conversation (`odd distances 1, 3, ..., 2*k - 1 < limit`).
 */
export function expectedOlderFromAround(limit: number) {
  return Math.max(1, Math.floor(limit / 2));
}

/** Merges two message slices without duplicates, sorted ascending by `seq`; `preferred` wins without rolling back voice revisions. */
export function mergeMessagesBySeq(older: readonly Message[], preferred: readonly Message[]): Message[] {
  if (!older.length) return bySeq(preferred);
  if (!preferred.length) return bySeq(older);
  const merged = new Map<string, Message>();
  for (const message of older) merged.set(message.id, message);
  // The preferred (newer/live) read wins: it carries deletions, reactions and choices made since an older read,
  // while preserving monotonic deletions and newer voice transcript revisions.
  for (const message of preferred) {
    merged.set(message.id, mergeMessageRecord(merged.get(message.id), message, "snapshot"));
  }
  return bySeq([...merged.values()]);
}

/**
 * Merges a `?around=<anchorID>&limit=<limit>` page fetched at the top boundary of `current`.
 * Reports the deduplicated ascending slice, how many genuinely new messages were added, and
 * whether even older messages can still exist on the server.
 */
export function prependOlderPage({
  current,
  anchorID,
  page,
  limit = historyPageLimit,
}: {
  current: readonly Message[];
  anchorID: string;
  page: readonly Message[];
  limit?: number;
}): { messages: Message[]; addedCount: number; olderCount: number; hasMoreOlder: boolean } {
  const orderedCurrent = bySeq(current);
  const orderedPage = bySeq(page);
  const anchor = orderedCurrent.find((item) => item.id === anchorID)
    ?? orderedPage.find((item) => item.id === anchorID);
  if (!anchor || !orderedPage.length) {
    return { messages: orderedCurrent, addedCount: 0, olderCount: 0, hasMoreOlder: false };
  }
  const existingIDs = new Set(orderedCurrent.map((item) => item.id));
  const olderCount = orderedPage.filter((item) => item.seq < anchor.seq).length;
  const addedCount = orderedPage.filter((item) => !existingIDs.has(item.id)).length;
  const messages = mergeMessagesBySeq(orderedPage, orderedCurrent);
  const hasMoreOlder = olderCount >= expectedOlderFromAround(limit) && addedCount > 0;
  return { messages, addedCount, olderCount, hasMoreOlder };
}

/**
 * Keeps older paginated messages contiguous across live `latest` refreshes: if `nextLatest`
 * slid forward by a few messages while the reader is viewing older history, messages from
 * `previousLatest` that scrolled out of `nextLatest` stay in the contiguous prefix; if a
 * reconnect jumped across an un-fetched gap, stale older pages are dropped instead of stitching a gap.
 */
export function retainContiguousOlder(
  older: readonly Message[],
  previousLatest: readonly Message[],
  nextLatest: readonly Message[],
): Message[] {
  if (!older.length) return [];
  const combinedPrevious = mergeMessagesBySeq(older, previousLatest);
  if (!nextLatest.length) return combinedPrevious;
  if (!overlapsOrTouches(combinedPrevious, nextLatest)) return [];
  const oldestNextSeq = Math.min(...nextLatest.map((item) => item.seq));
  const nextIDs = new Set(nextLatest.map((item) => item.id));
  // Keep one overlapping boundary message so `overlaps(nextLatest, retained)` stays true too.
  const boundary = nextLatest.reduce((min, item) => (item.seq < min.seq ? item : min), nextLatest[0]);
  const prefix = combinedPrevious.filter((item) => item.seq < oldestNextSeq && !nextIDs.has(item.id));
  return prefix.length ? [...prefix, boundary] : [];
}

export function overlaps(latest: readonly Message[], window: readonly Message[]) {
  if (!latest.length || !window.length) return true;
  const ids = new Set(latest.map((message) => message.id));
  if (window.some((message) => ids.has(message.id))) return true;
  const oldestLatest = Math.min(...latest.map((message) => message.seq));
  const newestWindow = Math.max(...window.map((message) => message.seq));
  return newestWindow >= oldestLatest;
}

function overlapsOrTouches(olderSpan: readonly Message[], newerSpan: readonly Message[]) {
  if (overlaps(newerSpan, olderSpan)) return true;
  const newestOlder = Math.max(...olderSpan.map((item) => item.seq));
  const oldestNewer = Math.min(...newerSpan.map((item) => item.seq));
  return oldestNewer <= newestOlder + 1;
}

export function bySeq(messages: readonly Message[]) {
  return messages.map((message, index) => ({ message, index }))
    .sort((left, right) => left.message.seq - right.message.seq || left.index - right.index)
    .map(({ message }) => message);
}
