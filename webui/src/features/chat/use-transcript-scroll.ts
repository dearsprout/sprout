import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { api } from "@/client/api";
import type { Session } from "@/client/api";
import { historyPageLimit } from "./anchored-history";
import type { useConversation } from "./use-conversation";
import type { TimelineRow } from "./use-timeline-rows";
import type { ActiveConversation } from "./use-message-queue";
import type { RefObject } from "react";
import {
  buildVirtualLayout,
  captureViewportAnchor,
  computeVirtualWindow,
  estimateMessageRowHeight,
  restoreViewportAnchor,
} from "./virtual-window";
import type { ViewportAnchor } from "./virtual-window";
import { rememberedHeight, setChatScrolling } from "./widget";

/** Where the reader was when an app was opened from the chat. `back` is set once they return with the app's back button. */
type ReadingPlace = { sessionID: string; anchor: ViewportAnchor; heights: Map<string, number>; asked?: boolean };
const readingPlace: { left?: ReadingPlace; back?: ReadingPlace } = {};

/** The next time this session is shown, it opens where the reader left it for an app. */
export function returnToReading(sessionID?: string) {
  readingPlace.back = readingPlace.left?.sessionID === sessionID ? readingPlace.left : undefined;
  readingPlace.left = undefined;
}

export const latestTolerance = 12;
const topPaginationThreshold = 320;

/**
 * The transcript's virtual window and reading position: follows the newest line, holds the reader's place when rows
 * above change, and returns to it after older pages or an opened app.
 */
export function useTranscriptScroll({ session, conversation, rows: preparedRows, pinnedKeys, mobile, following, keepPlace, activeConversation, mounted, fitOn }: {
  session?: Session;
  conversation: ReturnType<typeof useConversation>;
  rows: TimelineRow[];
  /** Rows that stay mounted while they are used, wherever the reader scrolls. */
  pinnedKeys: Set<string>;
  mobile: boolean;
  /** A reply is coming in at the end. */
  following: () => boolean;
  /** A message is about to be revealed, so leaving an older window does not jump to the end. */
  keepPlace: boolean;
  activeConversation: ActiveConversation;
  mounted: RefObject<boolean>;
  /** Everything that changes the height left for the transcript; always the same number of entries. */
  fitOn: readonly unknown[];
}) {
  const { messages, refresh, historical, hasMoreOlder, loadingOlder, olderError, loadOlder } = conversation;
  const [showJumpToLatest, setShowJumpToLatest] = useState(false);
  const surface = useRef<HTMLElement>(null);
  const composerDock = useRef<HTMLDivElement>(null);
  const scrollPanel = useRef<HTMLDivElement>(null);
  const listContainer = useRef<HTMLDivElement>(null);
  const pinned = useRef(true);
  const jumpFrame = useRef<number>(undefined);

  /** Easing toward the bottom while a reply streams in (see `stickToBottom`). */
  const followFrame = useRef<number>(undefined);

  /** Set while the chat moves under the reader; runs shortly after it stops. */
  const scrollEnd = useRef<number>(undefined);

  const owedScroll = useRef(0);
  useEffect(() => () => {
    if (scrollEnd.current === undefined) return;
    window.clearTimeout(scrollEnd.current);
    setChatScrolling(false);
  }, []);
  const smoothFollow = useRef(following);
  smoothFollow.current = following;
  const scrollDimensions = useRef<{ height: number; viewport: number }>(undefined);

  // Virtual window measurement & scroll anchor state.
  const measuredHeights = useRef(new Map<string, number>());

  const rowElements = useRef(new Map<string, HTMLElement>());
  const rowObserver = useRef<ResizeObserver>(undefined);
  const [layoutRevision, setLayoutRevision] = useState(0);

  const [viewportMetrics, setViewportMetrics] = useState({
    scrollTop: 0,
    viewportHeight: 680,
    listOffsetTop: 0,
    listWidth: 680,
  });

  const readingAnchor = useRef<ViewportAnchor>(undefined);
  const conversationRef = useRef(conversation);
  conversationRef.current = conversation;
  const prependAnchor = useRef<{ sessionID?: string; firstKey?: string; count: number; anchor?: ViewportAnchor }>({ count: 0 });
  const timelineKeys = useMemo(() => preparedRows.map((row) => row.entry.key), [preparedRows]);

  const keyToIndex = useMemo(() => {
    const map = new Map<string, number>();
    timelineKeys.forEach((key, index) => map.set(key, index));
    // A reply keeps the row it streamed in; it is still found by its message.
    preparedRows.forEach(({ entry }, index) => { if ("message" in entry) map.set(entry.message.id, index); });
    return map;
  }, [timelineKeys]);

  const keyToIndexRef = useRef(keyToIndex);
  keyToIndexRef.current = keyToIndex;

  const virtualLayout = useMemo(() => {
    void layoutRevision;
    const heights = new Float64Array(preparedRows.length);
    for (let i = 0; i < preparedRows.length; i++) {
      const row = preparedRows[i];
      const known = measuredHeights.current.get(row.entry.key);
      heights[i] = known ?? estimateMessageRowHeight({
        message: "message" in row.entry ? row.entry.message : undefined,
        containerWidth: viewportMetrics.listWidth,
        mobile,
        topSpacing: row.topSpacing,
        hasTimestamp: row.showTimestamp,
        hasReactionBadge: row.hasReactionBadge,
        pageHeight: (id) => rememberedHeight(id, mobile),
      });
    }
    return buildVirtualLayout(heights);
  }, [preparedRows, layoutRevision, viewportMetrics.listWidth, mobile]);

  const virtualLayoutRef = useRef(virtualLayout);
  virtualLayoutRef.current = virtualLayout;
  const timelineKeysRef = useRef(timelineKeys);
  timelineKeysRef.current = timelineKeys;

  // The pages last seen stay mounted, so scrolling away and back neither reloads them nor resets what was done there.
  const pageRows = useRef<string[]>([]);

  const pinnedRows = useMemo(() => new Set([...pinnedKeys].map((id) => timelineKeys[keyToIndex.get(id) ?? -1] ?? id)), [pinnedKeys, timelineKeys, keyToIndex]);
  const virtualWindow = useMemo(
    () => computeVirtualWindow(virtualLayout, timelineKeys, {
      scrollTop: viewportMetrics.scrollTop,
      listOffsetTop: viewportMetrics.listOffsetTop,
      viewportHeight: viewportMetrics.viewportHeight,
      pinnedKeys: pageRows.current.length ? new Set([...pinnedRows, ...pageRows.current]) : pinnedRows,
    }),
    [virtualLayout, timelineKeys, viewportMetrics.scrollTop, viewportMetrics.listOffsetTop, viewportMetrics.viewportHeight, pinnedRows],
  );

  useEffect(() => {
    const near = preparedRows.slice(virtualWindow.startIndex, virtualWindow.endIndex)
      .filter(({ blocks }) => blocks.some(({ kind }) => kind === "widget")).map(({ entry }) => entry.key);
    if (near.length) pageRows.current = [...near, ...pageRows.current.filter((key) => !near.includes(key))].slice(0, 5);
  }, [preparedRows, virtualWindow]);

  const captureCurrentAnchor = useCallback(() => {
    const panel = scrollPanel.current;
    const list = listContainer.current;
    if (!panel) return undefined;
    const listOffsetTop = transcriptOffset(panel, list);
    const fallback = captureViewportAnchor(virtualLayoutRef.current, timelineKeysRef.current, panel.scrollTop, listOffsetTop);
    if (!fallback) return undefined;
    const mountedNode = rowElements.current.get(fallback.key);
    if (mountedNode?.isConnected) {
      const offsetFromViewportTop = mountedNode.getBoundingClientRect().top - panel.getBoundingClientRect().top;
      return { key: fallback.key, offsetFromViewportTop };
    }
    return fallback;
  }, []);

  const maybeTriggerOlderLoad = useCallback((panel: HTMLDivElement) => {
    if (
      pinned.current
      || conversation.loading
      || loadingOlder
      || Boolean(olderError)
      || !hasMoreOlder
      || Boolean(session?.archived)
      || panel.scrollHeight <= panel.clientHeight
      || panel.scrollTop > topPaginationThreshold
    ) {
      return;
    }
    readingAnchor.current = captureCurrentAnchor() ?? readingAnchor.current;
    prependAnchor.current = {
      sessionID: session?.id,
      firstKey: timelineKeysRef.current[0],
      count: timelineKeysRef.current.length,
      anchor: readingAnchor.current,
    };
    void loadOlder(false, Boolean(session?.archived));
  }, [captureCurrentAnchor, conversation.loading, hasMoreOlder, loadOlder, loadingOlder, olderError, session?.archived, session?.id]);

  // Set up ResizeObserver for mounted virtual rows so dynamic text, lazy images and new replies keep exact offsets.
  useLayoutEffect(() => {
    const observer = new ResizeObserver((entries) => {
      const panel = scrollPanel.current;
      const list = listContainer.current;
      let changed = false;
      const anchorKey = readingAnchor.current?.key;
      const anchorIndex = anchorKey !== undefined ? (keyToIndexRef.current.get(anchorKey) ?? -1) : -1;
      let scrollAdjustment = 0;

      for (const entry of entries) {
        const element = entry.target as HTMLElement;
        const key = element.dataset.timelineKey;
        if (!key) continue;
        const height = element.offsetHeight;
        if (height <= 0) continue;
        const previous = measuredHeights.current.get(key);
        if (previous === undefined || Math.abs(previous - height) >= 0.5) {
          const itemIndex = keyToIndexRef.current.get(key) ?? -1;
          const expectedBefore = previous ?? (itemIndex >= 0 && itemIndex < virtualLayoutRef.current.heights.length
            ? virtualLayoutRef.current.heights[itemIndex]
            : height);
          measuredHeights.current.set(key, height);
          changed = true;
          if (panel && !pinned.current && anchorIndex >= 0 && itemIndex >= 0 && itemIndex < anchorIndex) {
            scrollAdjustment += height - expectedBefore;
          }
        }
      }

      if (panel && scrollAdjustment !== 0 && !pinned.current) {
        shiftReading(scrollAdjustment);
      } else if (panel && pinned.current && jumpFrame.current === undefined) {
        stickToBottom(panel);
      }

      if (changed) {
        setLayoutRevision((value) => value + 1);
        if (panel) {
          setViewportMetrics((prev) => ({
            scrollTop: panel.scrollTop,
            viewportHeight: panel.clientHeight || prev.viewportHeight,
            listOffsetTop: transcriptOffset(panel, list),
            listWidth: list?.clientWidth || prev.listWidth,
          }));
        }
      }
    });
    rowObserver.current = observer;
    for (const element of rowElements.current.values()) {
      observer.observe(element);
    }
    return () => {
      observer.disconnect();
      rowObserver.current = undefined;
    };
  }, []);

  const bindRowRef = useCallback((key: string, node: HTMLDivElement | null) => {
    const previous = rowElements.current.get(key);
    if (previous && previous !== node) {
      rowObserver.current?.unobserve(previous);
      rowElements.current.delete(key);
    }
    if (node) {
      rowElements.current.set(key, node);
      rowObserver.current?.observe(node);
    }
  }, []);

  function syncViewportMetrics(panel: HTMLDivElement) {
    const list = listContainer.current;
    const next = {
      scrollTop: panel.scrollTop,
      viewportHeight: panel.clientHeight || 680,
      listOffsetTop: transcriptOffset(panel, list),
      listWidth: list?.clientWidth || panel.clientWidth || 680,
    };
    // Scrolling draws nothing new until another row comes near, so most scroll events end here.
    const range = (metrics: typeof next) => {
      const { startIndex, endIndex } = computeVirtualWindow(virtualLayoutRef.current, timelineKeysRef.current, metrics);
      return `${startIndex}:${endIndex}`;
    };
    setViewportMetrics((prev) => (
      Math.abs(prev.viewportHeight - next.viewportHeight) < 1
      && Math.abs(prev.listWidth - next.listWidth) < 1
      && range(prev) === range(next)
    ) ? prev : next);
  }

  /**
   * Keeps the reading position when rows above it change height. Writing scrollTop would end a flick on a phone,
   * so while the chat moves the list itself takes the difference; it is settled once the chat has come to rest.
   */
  function shiftReading(delta: number) {
    const panel = scrollPanel.current;
    const list = listContainer.current;
    if (!panel || !list || !delta) return;
    if (scrollEnd.current === undefined || panel.scrollTop < Math.abs(owedScroll.current + delta) + panel.clientHeight) {
      settleScroll(delta);
      return;
    }
    owedScroll.current += delta;
    list.style.marginTop = `${-owedScroll.current}px`;
  }

  function settleScroll(extra = 0) {
    const panel = scrollPanel.current;
    const owed = owedScroll.current + extra;
    owedScroll.current = 0;
    listContainer.current?.style.removeProperty("margin-top");
    if (panel && owed) panel.scrollTop = Math.max(0, panel.scrollTop + owed);
  }

  function noteScrolling() {
    if (scrollEnd.current === undefined) setChatScrolling(true);
    window.clearTimeout(scrollEnd.current);
    scrollEnd.current = window.setTimeout(() => {
      scrollEnd.current = undefined;
      settleScroll();
      setChatScrolling(false);
    }, 300);
  }

  /** A card further up or down was measured before it is reached: its place takes that height, the reader stays put. */
  function reserveCard() {
    const panel = scrollPanel.current;
    if (!panel) return;
    const { key } = captureViewportAnchor(virtualLayoutRef.current, timelineKeysRef.current, panel.scrollTop, transcriptOffset(panel, listContainer.current)) ?? {};
    const top = () => virtualLayoutRef.current.offsets[keyToIndexRef.current.get(key ?? "") ?? 0] ?? 0;
    const before = top();
    flushSync(() => setLayoutRevision((value) => value + 1));
    if (pinned.current) stickToBottom(panel);
    else shiftReading(top() - before);
  }

  function fitMessageViewport() {
    const panel = scrollPanel.current;
    if (!panel?.clientHeight) return;
    const height = panel.scrollHeight;
    const viewport = panel.clientHeight;
    const bottom = Math.max(0, height - viewport);
    scrollDimensions.current = { height, viewport };
    if (jumpFrame.current !== undefined) return;
    if (pinned.current) stickToBottom(panel);
    syncViewportMetrics(panel);
    // While following, a line still easing into view is not “away from the latest”.
    setShowJumpToLatest(!pinned.current && bottom - panel.scrollTop > latestTolerance);
  }

  /**
   * Keeps a following reader on the newest line. While a reply streams in, each new line eases into view
   * (about 80 ms time constant) instead of snapping a whole line up; otherwise, or for a large change, it jumps.
   * Only refs are read, so the row observer's first-render closure stays correct.
   */
  function stickToBottom(panel: HTMLDivElement) {
    const bottom = panel.scrollHeight - panel.clientHeight;
    if (panel.scrollTop >= bottom) return;
    if (!smoothFollow.current() || bottom - panel.scrollTop > panel.clientHeight / 2
        || window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      cancelFollow();
      panel.scrollTop = bottom;
      return;
    }
    if (followFrame.current !== undefined) return;
    let last = performance.now();
    const step = (now: number) => {
      const target = panel.scrollHeight - panel.clientHeight;
      const gap = target - panel.scrollTop;
      if (!pinned.current || gap <= 1.5) {
        if (pinned.current && gap > 0) panel.scrollTop = target;
        followFrame.current = undefined;
        syncViewportMetrics(panel);
        return;
      }
      panel.scrollTop += Math.max(1, gap * (1 - Math.exp(-(now - last) / 80)));
      last = now;
      followFrame.current = requestAnimationFrame(step);
    };
    followFrame.current = requestAnimationFrame(step);
  }

  function cancelFollow() {
    if (followFrame.current === undefined) return;
    cancelAnimationFrame(followFrame.current);
    followFrame.current = undefined;
  }

  function scrollToLatest() {
    cancelJump();
    pinned.current = true;
    readingAnchor.current = undefined;
    const panel = scrollPanel.current;
    if (panel) {
      panel.scrollTop = Math.max(0, panel.scrollHeight - panel.clientHeight);
    }
    fitMessageViewport();
  }

  function cancelJump() {
    if (jumpFrame.current === undefined) return;
    cancelAnimationFrame(jumpFrame.current);
    jumpFrame.current = undefined;
  }

  function animateToLatest() {
    const panel = scrollPanel.current;
    if (!panel || window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      scrollToLatest();
      return;
    }
    cancelJump();
    const from = panel.scrollTop;
    const distance = panel.scrollHeight - panel.clientHeight - from;
    const duration = Math.min(550, 230 + 55 * Math.log1p(Math.max(0, distance) / Math.max(1, panel.clientHeight)));
    const start = performance.now();
    pinned.current = false;
    const advance = (now: number) => {
      const progress = Math.min(1, (now - start) / duration);
      if (progress === 1) {
        scrollToLatest();
        return;
      }
      const bottom = panel.scrollHeight - panel.clientHeight;
      panel.scrollTop = from + (bottom - from) * (1 - (1 - progress) ** 3);
      syncViewportMetrics(panel);
      jumpFrame.current = requestAnimationFrame(advance);
    };
    jumpFrame.current = requestAnimationFrame(advance);
  }

  function onScroll(panel: HTMLDivElement) {
    if (jumpFrame.current !== undefined || followFrame.current !== undefined) return;
    if (panel.scrollHeight !== scrollDimensions.current?.height || panel.clientHeight !== scrollDimensions.current?.viewport) {
      // Browsers can scroll when layout changes before the resize observer runs.
      fitMessageViewport();
      return;
    }
    noteScrolling();
    syncViewportMetrics(panel);
    const away = panel.scrollHeight - panel.clientHeight - panel.scrollTop > latestTolerance;
    pinned.current = !away;
    if (away) {
      readingAnchor.current = captureCurrentAnchor();
      maybeTriggerOlderLoad(panel);
    } else {
      readingAnchor.current = undefined;
    }
    setShowJumpToLatest(away);
  }

  function interruptMotion() {
    cancelJump();
    cancelFollow();
  }

  /** Stops following, so the next change of content leaves the reader where they are. */
  function release() {
    cancelJump();
    pinned.current = false;
  }

  /** Remembers the top message before an app opens over the chat. */
  function rememberPlace() {
    const anchor = pinned.current ? undefined : captureCurrentAnchor();
    const entry = anchor && preparedRows[keyToIndex.get(anchor.key) ?? -1]?.entry;
    const key = entry && "message" in entry ? entry.message.id : anchor?.key;
    readingPlace.left = session && anchor && key ? { sessionID: session.id, anchor: { ...anchor, key }, heights: new Map(measuredHeights.current) } : undefined;
  }

  /** Scrolls a message towards the middle: exactly when it is on screen, by its estimated place otherwise. */
  function centre(row: HTMLElement | number) {
    const panel = scrollPanel.current;
    if (!panel) return;
    release();
    if (typeof row === "number") {
      const itemTop = transcriptOffset(panel, listContainer.current) + virtualLayout.offsets[row];
      panel.scrollTop = Math.max(0, itemTop - Math.max(0, (panel.clientHeight - virtualLayout.heights[row]) / 2));
      syncViewportMetrics(panel);
      return;
    }
    row.focus({ preventScroll: true });
    const bounds = row.getBoundingClientRect();
    const inset = Math.max(0, (panel.clientHeight - bounds.height) / 2);
    panel.scrollTop += bounds.top - panel.getBoundingClientRect().top - inset;
    syncViewportMetrics(panel);
    readingAnchor.current = captureCurrentAnchor();
    setShowJumpToLatest(panel.scrollHeight - panel.clientHeight - panel.scrollTop > latestTolerance);
  }

  useLayoutEffect(() => {
    measuredHeights.current.clear();
    if (readingPlace.back && readingPlace.back.sessionID === session?.id) {
      measuredHeights.current = new Map(readingPlace.back.heights);
      setLayoutRevision((value) => value + 1);
    }
    readingAnchor.current = undefined;
    prependAnchor.current = { sessionID: session?.id, count: 0 };
  }, [session?.id, refresh]);

  useLayoutEffect(() => {
    const panel = scrollPanel.current;
    if (!panel) return;
    fitMessageViewport();
    let observedWidth = listContainer.current?.clientWidth ?? panel.clientWidth;
    const observer = new ResizeObserver(() => {
      const list = listContainer.current;
      if (list && Math.abs(list.clientWidth - observedWidth) > 1) {
        observedWidth = list.clientWidth;
        measuredHeights.current.clear();
        setLayoutRevision((v) => v + 1);
      }
      fitMessageViewport();
    });
    observer.observe(panel);
    if (panel.firstElementChild) observer.observe(panel.firstElementChild);
    return () => {
      observer.disconnect();
      cancelJump();
    };
  }, []);

  // The transcript keeps the floating composer's height free at its end, and follows it as the draft grows.
  useLayoutEffect(() => {
    const dock = composerDock.current;
    if (!mobile || !dock) return;
    const measure = () => {
      surface.current?.style.setProperty("--sprout-composer-dock", `${dock.offsetHeight}px`);
      fitMessageViewport();
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(dock, { box: "border-box" });
    return () => observer.disconnect();
  }, [mobile]);

  useLayoutEffect(() => {
    scrollToLatest();
  }, [session?.id]);

  // Preserve the first visible message ID and its exact pixel offset when older messages are prepended.
  useLayoutEffect(() => {
    const panel = scrollPanel.current;
    const list = listContainer.current;
    const firstKey = timelineKeys[0];
    const snapshot = prependAnchor.current;

    if (
      panel
      && !pinned.current
      && snapshot.sessionID === session?.id
      && snapshot.count > 0
      && timelineKeys.length > snapshot.count
      && snapshot.firstKey
      && firstKey !== snapshot.firstKey
    ) {
      const anchor = readingAnchor.current ?? snapshot.anchor ?? { key: snapshot.firstKey, offsetFromViewportTop: 0 };
      const listOffsetTop = transcriptOffset(panel, list);
      const targetScrollTop = restoreViewportAnchor(virtualLayout, keyToIndex, anchor, listOffsetTop);
      if (targetScrollTop !== undefined) {
        panel.scrollTop = targetScrollTop;
        const mountedAnchor = rowElements.current.get(anchor.key);
        if (mountedAnchor?.isConnected) {
          const actualOffset = mountedAnchor.getBoundingClientRect().top - panel.getBoundingClientRect().top;
          const delta = actualOffset - anchor.offsetFromViewportTop;
          if (Math.abs(delta) >= 0.5) panel.scrollTop += delta;
        }
        syncViewportMetrics(panel);
      }
    }

    prependAnchor.current = {
      sessionID: session?.id,
      firstKey,
      count: timelineKeys.length,
      anchor: readingAnchor.current,
    };
  }, [timelineKeys, session?.id, virtualLayout, keyToIndex]);

  // Coming back from an app: the message that was at the top returns to the same height, without a highlight.
  // A message from an older page is read again first.
  useLayoutEffect(() => {
    const place = readingPlace.back;
    const panel = scrollPanel.current;
    if (!place || !session || place.sessionID !== session.id || conversation.loadedFor !== session.id || !panel?.clientHeight) return;
    const { key, offsetFromViewportTop } = place.anchor;
    const top = restoreViewportAnchor(virtualLayout, keyToIndex, place.anchor, transcriptOffset(panel, listContainer.current));
    if (top === undefined) {
      if (place.asked) return;
      place.asked = true;
      const drop = () => { if (readingPlace.back === place) readingPlace.back = undefined; };
      void api.messagesAround(session.id, key, AbortSignal.timeout(8000), historyPageLimit).then((window) => {
        if (readingPlace.back !== place) return;
        if (!mounted.current || activeConversation.current.id !== place.sessionID
          || conversationRef.current.anchorAt(place.sessionID, key, window) === "missing") drop();
      }).catch(drop);
      return;
    }
    cancelJump();
    pinned.current = false;
    panel.scrollTop = top;
    readingAnchor.current = place.anchor;
    const row = rowElements.current.get(timelineKeys[keyToIndex.get(key)!]);
    if (row?.isConnected) {
      panel.scrollTop += row.getBoundingClientRect().top - panel.getBoundingClientRect().top - offsetFromViewportTop;
      readingPlace.back = undefined;
    }
    syncViewportMetrics(panel);
    setShowJumpToLatest(panel.scrollHeight - panel.clientHeight - panel.scrollTop > latestTolerance);
  }, [session?.id, conversation.loadedFor, messages, keyToIndex, virtualLayout, virtualWindow.renderedIndices]);

  const wasHistorical = useRef(historical);
  useLayoutEffect(() => {
    if (wasHistorical.current && !historical && !keepPlace) scrollToLatest();
    wasHistorical.current = historical;
  }, [historical]);

  // At the latest message, the last row stays on the bottom edge when the keyboard, the composer's height
  // (multiline, references) or the transcript changes; a reader scrolled back is left where they are.
  useLayoutEffect(() => {
    fitMessageViewport();
  }, fitOn);

  return {
    surface, composerDock, scrollPanel, listContainer, virtualLayout, virtualWindow, keyToIndex, showJumpToLatest,
    bindRowRef, reserveCard, scrollToLatest, animateToLatest, onScroll, interruptMotion, release, rememberPlace, centre,
  };
}

/** List position in the scroll container's content coordinates, independent of offsetParent. */
function transcriptOffset(panel: HTMLElement, list: HTMLElement | null) {
  return list ? list.getBoundingClientRect().top - panel.getBoundingClientRect().top + panel.scrollTop : 0;
}
