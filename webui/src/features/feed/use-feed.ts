import { useEffect, useRef, useState } from "react";
import { APIError, api, newRequestID, streamFeed } from "@/client/api";
import type { FeedEvent, FeedPage, FeedPost, FeedPreferences, FeedRun, FeedSchedule, FeedStatus } from "@/client/api";
import { errorMessage } from "@/client/format";
import { insertFeedPost, refreshFeedReading } from "./feed-reading";
import { placeRebuilt, rebuildOrder } from "./feed-order";
import { readFeedWireV2, wireBatchBusy, wireBatchSettled, wireNotice } from "./feed-wire";
import type { FeedTailResult, FeedWireCursor } from "./feed-wire";
import { term } from "@/lib/skin-theme";

/** One tail batch. A retry resumes the same server batch from the committed sequence. */
type TailBatch = { id: string; locale: string; cursor: FeedWireCursor };
/**
 * Feed continuation, worded like iOS `FeedScreen.continuationFooter`. `resume` keeps the same batch ID for
 * the retry (busy service or a dropped stream); a finished batch starts a new one.
 */
type TailState = { phase: "loading" } | { phase: "notice"; message?: string; resume: boolean };


function wait(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    const timer = window.setTimeout(done, ms);
    signal.addEventListener("abort", done, { once: true });
    function done() { window.clearTimeout(timer); signal.removeEventListener("abort", done); resolve(); }
  });
}

export function useFeed() {
  const [posts, setPosts] = useState<FeedPost[]>([]);
  const loaded = useRef(false);
  const [preferences, setPreferences] = useState<FeedPreferences>();
  const [runs, setRuns] = useState<FeedRun[]>([]);
  const [status, setStatus] = useState<FeedStatus>();
  const [schedule, setSchedule] = useState<FeedSchedule>();
  const [scheduleError, setScheduleError] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  const [next, setNext] = useState<string>();
  const [paging, setPaging] = useState(false);
  const [historyReady, setHistoryReady] = useState(false);
  const [tail, setTail] = useState<TailState>();
  const [olderError, setOlderError] = useState(false);
  const lifetime = useRef<AbortController>(null);
  const paged = useRef(false);
  const pagingNow = useRef(false);
  const postVersions = useRef(new Map<string, number>());
  const postClock = useRef(0);
  const scheduleVersion = useRef(0);
  const visitSent = useRef(false);
  /** One ID per opening of the Feed: a retried or replayed visit counts once. */
  const visitID = useRef(newRequestID());
  /** The order revision of the last head snapshot; reorders send it and pages carry it in their cursor. */
  const orderRevision = useRef<number | undefined>(undefined);
  /** Set by `order_changed` or a stale cursor: the next head read replaces the cursor and the order. */
  const orderStale = useRef(false);
  /** Bumped by each reorder rebuild: pages requested before it are dropped. */
  const orderEpoch = useRef(0);
  const latestPosts = useRef(posts);
  latestPosts.current = posts;
  const batch = useRef<TailBatch>(undefined);
  const readingTail = useRef(false);
  /** Posts deleted here or found deleted; late snapshots, pages and stream frames cannot bring them back. */
  const deleted = useRef(new Set<string>());
  const seen = useRef(new Set<string>());
  const [regenerating, setRegenerating] = useState(false);
  const regenerateID = useRef<string>(undefined);

  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    return () => { controller.abort(); };
  }, []);

  function updateSchedule(value: FeedSchedule) {
    setSchedule((old) => !old || value.revision >= old.revision ? value : old);
    setScheduleError("");
  }

  async function readSchedule(signal = lifetime.current?.signal): Promise<FeedSchedule | undefined> {
    if (!signal || signal.aborted) return;
    const version = ++scheduleVersion.current;
    try {
      const result = await api.feedSchedule(signal);
      if (!signal.aborted && version === scheduleVersion.current) updateSchedule(result);
      return signal.aborted ? undefined : result;
    } catch (failure) {
      if (!signal.aborted && version === scheduleVersion.current) setScheduleError(errorMessage(failure));
    }
  }

  function markPost(id: string) {
    const version = ++postClock.current;
    postVersions.current.set(id, version);
    return version;
  }

  function replacePost(post: FeedPost) {
    if (deleted.current.has(post.id)) return;
    markPost(post.id);
    setPosts((old) => old.map((item) => item.id === post.id && (item.temporary || !post.temporary) ? post : item));
  }

  function forgetPost(id: string) {
    deleted.current.add(id);
    markPost(id);
    setPosts((old) => old.filter((item) => item.id !== id));
  }

  async function readPost(id: string, signal: AbortSignal) {
    const version = markPost(id);
    let post: FeedPost;
    try {
      post = await api.feedPost(id, signal);
    } catch (failure) {
      // A structured 404 for a saved post means it was deleted (here or on another device).
      if (!signal.aborted && failure instanceof APIError && failure.status === 404 && failure.structured) {
        setPosts((old) => {
          if (old.some((item) => item.id === id && !item.temporary)) {
            deleted.current.add(id);
            return old.filter((item) => item.id !== id);
          }
          return old;
        });
      }
      throw failure;
    }
    if (!signal.aborted && postVersions.current.get(id) === version) replacePost(post);
  }

  async function performPostUpdate(id: string, signal: AbortSignal, write: () => Promise<FeedPost>) {
    const version = postVersions.current.get(id);
    const post = await write();
    if (signal.aborted) return;
    if (postVersions.current.get(id) === version) replacePost(post);
    else await readPost(id, signal);
  }

  function rememberRun(run: FeedRun) {
    setRuns((old) => [run, ...old.filter((item) => item.id !== run.id)]);
  }

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let close: (() => void) | undefined;
    let timer: number | undefined;
    let request = 0;

    function queueRefresh() {
      if (timer === undefined) timer = window.setTimeout(() => { timer = undefined; void load(); }, 80);
    }

    function handleEvent(event: FeedEvent) {
      if (event.kind === "post_published" && event.lane !== "wire" && (event.newCount ?? 1) > 0 && event.postId) {
        void api.feedPost(event.postId, signal).then((post) => {
          if (!signal.aborted && !deleted.current.has(post.id) && !latestPosts.current.some((item) => item.id === post.id)) {
            setPosts((old) => insertFeedPost(old, post));
          }
        }).catch(() => {});
      }
      if (event.kind === "order_changed") orderStale.current = true;
      if (event.kind === "post_deleted" && event.postId) {
        // Removed from the list and from the temporary cards alike; no re-read can bring it back.
        forgetPost(event.postId);
        queueRefresh();
        return;
      }
      queueRefresh();
      if (event.kind === "schedule_changed") void readSchedule(signal);
      if (event.postId) void readPost(event.postId, signal).catch(() => { /* The main timeline reread still runs. */ });
    }

    async function loadStatus(id: number) {
      try {
        const value = await api.feedStatus(signal);
        if (!signal.aborted && id === request) setStatus(value);
      } catch (failure) {
        if (!signal.aborted && id === request) setStatus((previous) => previous ? { ...previous, wireAvailable: false } : undefined);
      }
    }

    async function load() {
      const id = ++request;
      const watermark = postClock.current;
      void loadStatus(id);
      try {
        const [page, prompt, recent] = await Promise.all([api.feed(undefined, signal), api.feedPreferences(signal), api.feedRuns(signal)]);
        if (signal.aborted || id !== request) return;
        setError("");
        const hold = loaded.current;
        loaded.current = true;
        setPosts((old) => {
          const previous = new Map(old.map((post) => [post.id, post]));
          const current = page.posts.filter((post) => !deleted.current.has(post.id)).map((post) => {
            const cached = previous.get(post.id);
            previous.delete(post.id);
            return cached && !cached.temporary && (postVersions.current.get(post.id) ?? 0) > watermark ? cached : post;
          });
          if (hold) {
            return refreshFeedReading(old, current, deleted.current);
          }
          return [...current, ...[...previous.values()].filter((post) => !deleted.current.has(post.id))];
        });
        if (page.orderRevision !== undefined) orderRevision.current = page.orderRevision;
        if (orderStale.current) {
          // The order changed: the head is the new truth. The screen stays while the pages below it are read
          // again from the head's cursor to the depth already shown, then the rebuilt order replaces them.
          orderStale.current = false;
          setOlderError(false);
          void rebuildTail(page, watermark);
        } else if (!paged.current) setNext(page.nextCursor);
        setHistoryReady(true);
        setPreferences(prompt);
        setRuns(recent);
        if (!close && typeof EventSource !== "undefined") {
          close = streamFeed(page.revision, handleEvent, () => { queueRefresh(); void readSchedule(signal); });
        }
      } catch (failure) {
        if (!signal.aborted && id === request) setError(errorMessage(failure));
      } finally {
        if (!signal.aborted && id === request) setLoading(false);
      }
    }

    void load();
    void readSchedule(signal);
    return () => { controller.abort(); close?.(); window.clearTimeout(timer); };
  }, [reload]);

  const supportsVisit = status !== undefined;
  useEffect(() => {
    const signal = lifetime.current?.signal;
    if (!supportsVisit || !signal || signal.aborted || visitSent.current) return;
    // A committed Feed mount is the only visit source: each opening of the Feed page or dialog mounts it once.
    // A page opened in a background tab counts when it is first shown. The deferred call also cancels on a
    // discarded Strict Mode mount.
    let timer: number | undefined;
    function send() {
      if (!signal || signal.aborted || visitSent.current || document.visibilityState !== "visible") return;
      visitSent.current = true;
      document.removeEventListener("visibilitychange", schedule);
      void api.visitFeed(visitID.current, signal).then(({ run }) => {
        if (!signal.aborted && run) rememberRun(run);
      }).catch(() => { /* A failed visit is never replayed as a write by the view. */ });
    }
    function schedule() {
      window.clearTimeout(timer);
      timer = window.setTimeout(send, 0);
    }
    if (document.visibilityState === "visible") schedule();
    else document.addEventListener("visibilitychange", schedule);
    return () => { window.clearTimeout(timer); document.removeEventListener("visibilitychange", schedule); };
  }, [supportsVisit]);

  /** Records that a saved post was actually on screen. Each post is sent once per opening of the Feed. */
  function markSeen(id: string) {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted || seen.current.has(id) || deleted.current.has(id)) return;
    seen.current.add(id);
    void api.markFeedPostSeen(id, signal).catch((failure) => {
      if (signal.aborted) return;
      if (!(failure instanceof APIError) || failure.status >= 500 || failure.status === 429) seen.current.delete(id);
    });
  }

  async function deletePost(id: string) {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted) return;
    try {
      await api.deleteFeedPost(id, signal);
    } catch (failure) {
      if (signal.aborted) return;
      // Already gone: the post is removed the same way.
      if (!(failure instanceof APIError && failure.status === 404)) throw failure;
    }
    if (!signal.aborted) forgetPost(id);
  }

  /** Asks the service to write a new edition from the current brief. A retry reuses the operation ID. */
  async function regenerate() {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted || regenerating) return;
    regenerateID.current ??= newRequestID();
    setRegenerating(true);
    try {
      const result = await api.regenerateFeed(regenerateID.current, signal);
      if (signal.aborted) return;
      regenerateID.current = undefined;
      const run = result && "state" in result ? result : result?.run;
      if (run) rememberRun(run);
      setReload((value) => value + 1);
    } catch (failure) {
      if (signal.aborted) return;
      // A rejected request will not be accepted on retry; a new attempt gets a new operation.
      if (failure instanceof APIError && failure.status < 500 && failure.status !== 429) regenerateID.current = undefined;
      throw failure;
    } finally {
      if (!signal.aborted) setRegenerating(false);
    }
  }

  /** Replaces the saved list with the new order to the depth shown before; older pages in flight are dropped. */
  async function rebuildTail(head: FeedPage, watermark: number) {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted) return;
    const epoch = ++orderEpoch.current;
    const depth = latestPosts.current.filter((post) => !post.temporary).length;
    pagingNow.current = true;
    setPaging(true);
    try {
      const result = await rebuildOrder(head, depth, (cursor) => api.feed(cursor, signal));
      if (signal.aborted || epoch !== orderEpoch.current) return;
      setPosts((old) => placeRebuilt(old, result.posts, deleted.current, (post) => (postVersions.current.get(post.id) ?? 0) > watermark));
      paged.current = !result.reset && result.posts.length > head.posts.length;
      setNext(result.nextCursor);
    } finally {
      if (!signal.aborted && epoch === orderEpoch.current) {
        pagingNow.current = false;
        setPaging(false);
      }
    }
  }

  async function more() {
    const signal = lifetime.current?.signal;
    if (!next || pagingNow.current || !signal || signal.aborted) return;
    const epoch = orderEpoch.current;
    pagingNow.current = true;
    setPaging(true);
    try {
      const page = await api.feed(next, signal);
      if (signal.aborted || epoch !== orderEpoch.current) return;
      paged.current = true;
      setPosts((old) => {
        const visible = new Set(old.map((post) => post.id));
        return [...old, ...page.posts.filter((post) => !visible.has(post.id) && !deleted.current.has(post.id))];
      });
      setNext(page.nextCursor);
      setOlderError(false);
    } catch (failure) {
      if (signal.aborted || epoch !== orderEpoch.current) return;
      if (failure instanceof APIError && failure.status === 409) {
        // The cursor predates a reorder. Re-read the head for a fresh cursor instead of retrying the old one.
        orderStale.current = true;
        setNext(undefined);
        setReload((value) => value + 1);
      } else setOlderError(true);
    } finally {
      if (!signal.aborted && epoch === orderEpoch.current) {
        pagingNow.current = false;
        setPaging(false);
      }
    }
  }

  /** Saves a new title or body against the post's revision. A conflict re-reads the post and reports it. */
  async function editPost(post: FeedPost, change: { title?: string; body?: string }, operation: string) {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted) return;
    try {
      const updated = await api.updateFeedPost(post.id, { id: operation, expectedRevision: post.postRevision ?? 0, ...change }, signal);
      if (!signal.aborted) replacePost(updated);
    } catch (failure) {
      if (signal.aborted) return;
      if (failure instanceof APIError && failure.status === 409) {
        await readPost(post.id, signal).catch(() => undefined);
        throw new Error(`这条${term.feed}已在别处更新，已显示最新内容。确认后可再次保存。`, { cause: failure });
      }
      throw failure;
    }
  }

  /**
   * Swaps a saved post with its saved neighbour above (-1) or below (1). The service permutes only these two
   * slots. The move shows at once; a conflict re-reads the head and asks for another try.
   */
  async function movePost(id: string, step: -1 | 1) {
    const signal = lifetime.current?.signal;
    const revision = orderRevision.current;
    if (!signal || signal.aborted || revision === undefined) return;
    const saved = posts.filter((post) => !post.temporary);
    const index = saved.findIndex((post) => post.id === id);
    const other = saved[index + step];
    if (index < 0 || !other) return;
    const order = step < 0 ? [id, other.id] : [other.id, id];
    const previous = posts;
    setPosts((old) => {
      const from = old.findIndex((post) => post.id === id);
      const to = old.findIndex((post) => post.id === other.id);
      if (from < 0 || to < 0) return old;
      const next = [...old];
      [next[from], next[to]] = [next[to], next[from]];
      return next;
    });
    try {
      const result = await api.reorderFeed({ id: newRequestID(), expectedRevision: revision, postIds: order }, signal);
      if (!signal.aborted && result && typeof result.revision === "number") orderRevision.current = result.revision;
    } catch (failure) {
      if (signal.aborted) return;
      setPosts(previous);
      orderStale.current = true;
      setReload((value) => value + 1);
      throw new Error(failure instanceof APIError && failure.status === 409 ? `${term.feed}顺序已更新，请再试一次。` : errorMessage(failure), { cause: failure });
    }
  }

  /** Full-text search over saved posts (`GET /feed/search`). */
  function search(query: string, cursor?: string, signal?: AbortSignal) {
    return api.searchFeed(query, cursor, signal);
  }

  async function continueTail(request: TailBatch) {
    const signal = lifetime.current?.signal;
    if (!status?.wireAvailable || !signal || signal.aborted || readingTail.current) return;
    readingTail.current = true;
    batch.current = request;
    setTail({ phase: "loading" });
    const receive = (post: FeedPost) => {
      if (signal.aborted || deleted.current.has(post.id)) return;
      setPosts((old) => {
        const previous = old.find((item) => item.id === post.id);
        if (!previous) return [...old, post];
        return previous.temporary && !post.temporary ? old.map((item) => item.id === post.id ? post : item) : old;
      });
    };
    try {
      const result = await readWire(request, signal, receive);
      if (signal.aborted) return;
      if (result.kind === "busy") {
        setTail({ phase: "notice", message: `正在准备另一批${term.feed}，请稍后重试。`, resume: true });
      } else {
        batch.current = undefined;
        const message = wireNotice(result);
        setTail(message ? { phase: "notice", message, resume: false } : undefined);
      }
    } catch {
      if (!signal.aborted) setTail({ phase: "notice", message: `加载中断。重试会继续读取本轮${term.feed}。`, resume: true });
    } finally {
      if (!signal.aborted) readingTail.current = false;
    }
  }

  /**
   * Create or reuse the durable batch, then read its stream and reconnect from the last committed
   * sequence until `done`. Leaving the page does not cancel the batch; a retry with the same ID continues it.
   */
  async function readWire(request: TailBatch, signal: AbortSignal, receive: (post: FeedPost) => void): Promise<FeedTailResult> {
    const handle = await api.createFeedWireBatch(request.id, request.locale, signal);
    if (wireBatchBusy(handle?.status) && request.cursor.received.size === 0) return { kind: "busy" };
    // A batch the service settles at once (no provider configured, say) closes here; a settled batch with cards
    // is read again by ID from the stream.
    if (wireBatchSettled(handle?.status) && (handle.units ?? 0) === 0) {
      return { kind: "done", units: request.cursor.received.size, reason: handle.reason ?? "complete" };
    }
    let stalled = 0;
    for (;;) {
      const before = request.cursor.afterSeq;
      try {
        const response = await api.feedWireStream(request.id, request.cursor.afterSeq, request.locale, signal);
        const result = await readFeedWireV2(response, request.cursor, receive);
        if (result) return result;
      } catch (failure) {
        if (signal.aborted) throw failure;
        // A missing or rejected batch cannot be read by reconnecting.
        if (failure instanceof APIError && failure.status < 500 && failure.status !== 408 && failure.status !== 429) throw failure;
      }
      stalled = request.cursor.afterSeq > before ? 0 : stalled + 1;
      if (stalled >= 3) throw new Error(`${term.feed}续读已中断。`);
      await wait(Math.min(500 * 2 ** stalled, 4000), signal);
      if (signal.aborted) throw new DOMException("Aborted", "AbortError");
    }
  }

  function newBatch(): TailBatch {
    return { id: newRequestID(), locale: navigator.language || "und", cursor: { afterSeq: 0, received: new Set() } };
  }

  function requestTail() {
    if (!historyReady || pagingNow.current || error) return false;
    if (next) {
      void more();
      return true;
    }
    if (!status?.wireAvailable || readingTail.current || tail) return false;
    void continueTail(newBatch());
    return true;
  }

  function retryTail() {
    if (historyReady && !next && !pagingNow.current && !readingTail.current && status?.wireAvailable) {
      void continueTail(batch.current ?? newBatch());
    }
  }

  return {
    posts, preferences, setPreferences, runs, status, schedule, scheduleError, readSchedule, updateSchedule,
    loading, error, olderError, next, paging, more, reload: () => setReload((value) => value + 1),
    tail, requestTail, retryTail, performPostUpdate, rememberRun, signal: () => lifetime.current?.signal,
    markSeen, deletePost, regenerate, regenerating, editPost, movePost, canMove: orderRevision.current !== undefined, search,
  };
}
