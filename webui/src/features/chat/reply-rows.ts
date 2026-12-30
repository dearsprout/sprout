/**
 * The transcript row of each reply. The typing dots and the stored message of one reply share a row, so its bubble
 * grows in place instead of leaving the list and coming back.
 */
export type ReplyRows = {
  /** Row by stored message. */
  rows: Record<string, string>;
  /** Stored replies by turn. */
  counts: Record<string, number>;
  /** Rows of replies whose stored message is still being read, by turn. */
  unread: Record<string, string>;
};

export const noReplyRows: ReplyRows = { rows: {}, counts: {}, unread: {} };

/** The row the turn's next reply shows in. */
export function nextReplyRow({ counts }: ReplyRows, work: string) {
  return `live:${work}:${counts[work] ?? 0}`;
}

/** The stored message takes over the row its turn was showing. */
export function answerRow(state: ReplyRows, message: string, work: string): ReplyRows {
  if (state.rows[message]) return state;
  const row = nextReplyRow(state, work);
  return { rows: { ...state.rows, [message]: row }, counts: { ...state.counts, [work]: (state.counts[work] ?? 0) + 1 },
    unread: { ...state.unread, [work]: row } };
}

/** Ends the wait for replies a finished read covers; `read` is what was unread when it began. */
export function answersRead(state: ReplyRows, read: ReplyRows["unread"]): ReplyRows {
  const unread = Object.fromEntries(Object.entries(state.unread).filter(([work, row]) => read[work] !== row));
  return { ...state, unread };
}

/** Rows of the replies without a stored message on screen, shown as typing dots; `waiting` is the turn that is writing. */
export function liveReplies(state: ReplyRows, active: Iterable<string>, waiting: string | undefined, stored: ReadonlySet<string>) {
  return [...new Set([...Object.keys(state.unread), ...active])].flatMap((work) => {
    const unread = state.unread[work];
    const pending = unread && !stored.has(unread) ? unread : undefined;
    return pending ? [pending] : work === waiting ? [nextReplyRow(state, work)] : [];
  });
}
