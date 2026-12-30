import type { MessageSearchHit } from "@/client/api";

// Sidebar message search, shared by the mobile drawer and the desktop session switcher.
// Kept free of React so the request ordering can be tested on its own.

export type MessageSearchState = {
  query: string;
  hits: MessageSearchHit[];
  searching: boolean;
  error: string;
};

export type MessageSearcher = (term: string, signal: AbortSignal) => Promise<MessageSearchHit[]>;

type Timers = {
  set: (run: () => void, delay: number) => unknown;
  clear: (timer: unknown) => void;
};

const idle: MessageSearchState = { query: "", hits: [], searching: false, error: "" };

export function searchTerm(query: string) {
  return query.trim();
}

/**
 * Debounces typing, aborts the previous request and applies a response only while
 * its term is still the one in the field. Late responses and failures of replaced
 * requests are dropped.
 */
export function createMessageSearch(searcher: MessageSearcher, { delay = 250, timers }: { delay?: number; timers?: Timers } = {}) {
  const clock: Timers = timers ?? {
    set: (run, wait) => setTimeout(run, wait),
    clear: (timer) => clearTimeout(timer as ReturnType<typeof setTimeout>),
  };
  const search = searcher;
  let state = idle;
  let timer: unknown;
  let active: AbortController | undefined;
  const listeners = new Set<() => void>();

  function publish(next: Partial<MessageSearchState>) {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  }

  function stop() {
    if (timer !== undefined) clock.clear(timer);
    timer = undefined;
    active?.abort();
    active = undefined;
  }

  function run(term: string) {
    timer = undefined;
    const controller = new AbortController();
    active = controller;
    const current = () => active === controller && !controller.signal.aborted && searchTerm(state.query) === term;
    let request: Promise<MessageSearchHit[]>;
    try {
      request = search(term, controller.signal);
    } catch (failure) {
      request = Promise.reject(failure);
    }
    request.then((hits) => {
      if (!current()) return;
      active = undefined;
      publish({ hits: Array.isArray(hits) ? hits : [], searching: false, error: "" });
    }, (failure: unknown) => {
      if (!current()) return;
      active = undefined;
      publish({ searching: false, error: failure instanceof Error && failure.message ? failure.message : "搜索失败，请重试。" });
    });
  }

  function schedule() {
    stop();
    const term = searchTerm(state.query);
    if (!term) {
      publish({ hits: [], searching: false, error: "" });
      return;
    }
    // Earlier hits stay visible while the next term is read, like results that follow typing.
    publish({ searching: true, error: "" });
    timer = clock.set(() => run(term), delay);
  }

  return {
    getState: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    setQuery(query: string) {
      if (query === state.query) return;
      const changed = searchTerm(query) !== searchTerm(state.query);
      publish({ query });
      if (changed) schedule();
    },
    /** The × button: clears the field and the results. */
    cancel() {
      stop();
      publish(idle);
    },
    refresh() { schedule(); },
    dispose() {
      stop();
      listeners.clear();
    },
  };
}

export type MessageSearch = ReturnType<typeof createMessageSearch>;

/** Splits a snippet so every case-insensitive occurrence of the term can be emphasized. */
export function highlightParts(snippet: string, term: string) {
  const needle = term.trim().toLocaleLowerCase();
  if (!needle) return [{ text: snippet, match: false }];
  const haystack = snippet.toLocaleLowerCase();
  const parts: { text: string; match: boolean }[] = [];
  let cursor = 0;
  // Lower-casing can change length for a few scripts; fall back to no emphasis then.
  if (haystack.length !== snippet.length) return [{ text: snippet, match: false }];
  for (let found = haystack.indexOf(needle); found !== -1; found = haystack.indexOf(needle, cursor)) {
    if (found > cursor) parts.push({ text: snippet.slice(cursor, found), match: false });
    parts.push({ text: snippet.slice(found, found + needle.length), match: true });
    cursor = found + needle.length;
  }
  if (cursor < snippet.length) parts.push({ text: snippet.slice(cursor), match: false });
  return parts;
}

/** “昨天 · 主聊天”: when and where the message was written. */
export function searchSourceLabel(hit: Pick<MessageSearchHit, "createdAt" | "isPrimary" | "sessionTitle">, now = new Date()) {
  const time = new Date(hit.createdAt);
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const day = Number.isNaN(time.getTime()) ? ""
    : time.getTime() >= startOfToday && time.getTime() < startOfToday + 86_400_000 ? "今天"
      : time.getTime() >= new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1).getTime() && time.getTime() < startOfToday ? "昨天"
        : `${time.getMonth() + 1}月${time.getDate()}日`;
  // Only the primary chat is “主聊天”; other chats keep their own title.
  const place = hit.isPrimary ? "主聊天" : hit.sessionTitle || "未命名";
  return day ? `${day} · ${place}` : place;
}
