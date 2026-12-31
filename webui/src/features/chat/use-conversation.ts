import { expectReactionBurst } from "./reaction-burst";
import { answerRow, answersRead, noReplyRows } from "./reply-rows";
import type { ReplyRows } from "./reply-rows";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api, APIError, ConnectionError, isConnectionFailure, streamConversationEvents } from "@/client/api";
import type { Message, MessageReaction, SproutEvent, Work } from "@/client/api";
import { errorMessage } from "@/client/format";
import {
  anchorHistory,
  displayedHistory,
  historyPageLimit,
  mergeMessagesBySeq,
  mergeSnapshotWithLive,
  overlaps,
  parseEventMessage,
  prependOlderPage,
  redactMessages,
  replayStart,
  retainContiguousOlder,
  updateAnchored,
  upsertVoiceTranscript,
} from "./anchored-history";
import type { AnchoredHistory } from "./anchored-history";

const terminal = new Set(["completed", "failed", "cancelled"]);
/** The state a `work.*` event reports. */
const workState = (type: string) => type.startsWith("work.") ? type.slice(5) : undefined;
const streamSettleTime = 250;
/** The replay of earlier events is over once none has come for this long. */
const replayQuietTime = 120;

interface History {
  messages: Message[];
  /** The session whose read produced this history. */
  loadedFor?: string;
  /** The service's recommended starting event cursor for this snapshot. */
  eventCursor?: number;
}

interface PaginationState {
  sessionID?: string;
  olderMessages: Message[];
  hasMoreOlder: boolean;
  pagedOlder: boolean;
  loadingOlder: boolean;
  olderError: string;
}

const empty: History = { messages: [] };

/**
 * A turn's state as the session stream reports it. A work counts as a chat turn once the stream shows it answering a
 * user message or writing a reply.
 */
function trackWork(work: Work[], event: SproutEvent, message: Message | undefined, sessionID: string): Work[] {
  const id = event.workId;
  if (!id) return work;
  const index = work.findIndex((item) => item.id === id);
  const known = index >= 0 ? work[index] : undefined;
  const created = event.type === "message.created" ? message : undefined;
  const userMessage = created?.role === "user";
  const reply = created?.role === "assistant";
  const state = workState(event.type)
    ?? (reply && known && !terminal.has(known.state) ? "running" : known?.state ?? (userMessage ? "queued" : undefined));
  if (!state) return work;
  const next: Work = {
    id,
    sessionId: sessionID,
    kind: known?.kind === "chat" || userMessage || reply ? "chat" : known?.kind ?? "background",
    text: known?.text ?? (userMessage ? created.text : ""),
    state,
    error: event.type === "work.failed" ? failureText(event.data) : known?.error,
    updatedAt: event.createdAt ?? known?.updatedAt ?? new Date().toISOString(),
  };
  if (known && known.state === next.state && known.kind === next.kind && known.error === next.error && known.text === next.text) return work;
  // Newest first, like the service's former list.
  return index >= 0 ? work.map((item, at) => at === index ? next : item) : [next, ...work];
}

function failureText(data: unknown) {
  const reason = data && typeof data === "object" && "error" in data ? data.error : undefined;
  return typeof reason === "string" && reason ? reason : "本轮执行失败";
}
const emptyPagination: PaginationState = {
  olderMessages: [],
  hasMoreOlder: false,
  pagedOlder: false,
  loadingOlder: false,
  olderError: "",
};

/** How a search target was found: already shown, merged into the transcript, shown as a separate window, or gone. */
export type LocateOutcome = "loaded" | "anchored" | "history" | "missing";
type ConversationConnection = {
  paused: boolean;
  isPaused: () => boolean;
  reportFailure: () => void;
  takeAcceptedSession: (id: string) => boolean;
};

export function useConversation(
  sessionID: string | undefined,
  { paused, isPaused, reportFailure, takeAcceptedSession }: ConversationConnection,
) {
  const [history, setHistory] = useState<History>(empty);
  const [anchor, setAnchor] = useState<AnchoredHistory>();
  const [pagination, setPagination] = useState<PaginationState>(emptyPagination);
  const [deletedMessageIDs, setDeletedMessageIDs] = useState<Set<string>>(() => new Set());

  const activeAnchor = anchor?.sessionID === sessionID ? anchor : undefined;
  const activeOlder = pagination.sessionID === sessionID ? pagination.olderMessages : [];

  const messages = useMemo(() => {
    const base = activeAnchor && !activeAnchor.contiguous
      ? activeAnchor.messages
      : mergeMessagesBySeq(activeOlder, displayedHistory(history.messages, activeAnchor));
    return redactMessages(base, deletedMessageIDs);
  }, [history.messages, activeAnchor, activeOlder, deletedMessageIDs]);

  const latest = useRef({ history, messages, activeAnchor, pagination, deletedMessageIDs });
  latest.current = { history, messages, activeAnchor, pagination, deletedMessageIDs };

  const [replyRows, setReplyRows] = useState(noReplyRows);
  const liveRows = useRef(noReplyRows);
  const [work, setWork] = useState<{ sessionID?: string; items: Work[] }>({ items: [] });
  const liveWork = useRef<Work[]>([]);
  const [connected, setConnected] = useState(false);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [retryingSession, setRetryingSession] = useState<string>();
  const retryRequest = useRef<AbortController>(undefined);
  const scope = useRef<{
    id: string;
    generation: number;
    signal: AbortSignal;
    close: () => void;
    ensure: () => void;
    restore: (signal: AbortSignal) => Promise<void>;
  }>(undefined);
  const scopeGeneration = useRef(0);
  const activeRead = useRef<{ sessionID: string; promise: Promise<History> }>(undefined);
  const activeOlderRead = useRef<{
    sessionID: string;
    generation: number;
    anchorID: string;
    controller: AbortController;
    promise: Promise<boolean>;
  }>(undefined);
  const fetchEpoch = useRef(0);
  const voiceMutationEpoch = useRef(0);

  const refresh = useCallback((signal?: AbortSignal) => {
    if (!sessionID) return Promise.resolve(empty);
    if (activeRead.current?.sessionID === sessionID) return activeRead.current.promise;
    const epoch = ++fetchEpoch.current;
    const startedVoiceEpoch = voiceMutationEpoch.current;
    const promise = api.messagesPage(sessionID, signal, historyPageLimit).then(({ messages: fetchedMessages, eventCursor }) => {
      let resolved: Message[] = fetchedMessages;
      if (epoch === fetchEpoch.current && !signal?.aborted) {
        const previousHistory = latest.current.history;
        const previousMessages = previousHistory.loadedFor === sessionID ? previousHistory.messages : [];
        resolved = mergeSnapshotWithLive(
          previousMessages,
          fetchedMessages,
          latest.current.deletedMessageIDs,
          startedVoiceEpoch < voiceMutationEpoch.current,
        );
        const snapshot: History = { messages: resolved, loadedFor: sessionID, eventCursor };
        setHistory(snapshot);
        setPagination((prev) => {
          if (prev.sessionID !== sessionID) {
            return {
              sessionID,
              olderMessages: [],
              hasMoreOlder: fetchedMessages.length >= historyPageLimit,
              pagedOlder: false,
              loadingOlder: false,
              olderError: "",
            };
          }
          const retainedOlder = retainContiguousOlder(
            prev.olderMessages,
            previousMessages,
            resolved,
          );
          const droppedOlder = prev.olderMessages.length > 0 && retainedOlder.length === 0;
          return {
            ...prev,
            olderMessages: retainedOlder,
            hasMoreOlder: droppedOlder
              ? fetchedMessages.length >= historyPageLimit
              : prev.pagedOlder
                ? prev.hasMoreOlder
                : fetchedMessages.length >= historyPageLimit,
            pagedOlder: droppedOlder ? false : prev.pagedOlder,
          };
        });
        setAnchor((prev) => {
          if (!prev || prev.sessionID !== sessionID) return prev;
          return { ...prev, contiguous: overlaps(resolved, prev.messages) };
        });
        setError("");
      }
      return { messages: resolved, loadedFor: sessionID, eventCursor };
    }).catch((failure: unknown) => {
      if (epoch === fetchEpoch.current && !signal?.aborted) {
        if (isConnectionFailure(failure)) reportFailure();
        else {
          setError(errorMessage(failure));
          setHistory((previous) => previous.loadedFor === sessionID ? previous : { ...previous, loadedFor: sessionID });
        }
      }
      throw failure;
    }).finally(() => {
      if (activeRead.current?.promise === promise) activeRead.current = undefined;
    });
    activeRead.current = { sessionID, promise };
    return promise;
  }, [sessionID, reportFailure]);

  const loadOlder = useCallback((force = false, archived = false): Promise<boolean> => {
    const currentScope = scope.current;
    if (!sessionID || !currentScope || currentScope.id !== sessionID || isPaused() || archived) {
      return Promise.resolve(false);
    }
    const state = latest.current;
    if (state.history.loadedFor !== sessionID) return Promise.resolve(false);
    const pagState = state.pagination.sessionID === sessionID ? state.pagination : undefined;
    if (!pagState || !pagState.hasMoreOlder) return Promise.resolve(false);
    if (!force && pagState.olderError) return Promise.resolve(false);

    const shown = state.messages;
    const oldest = shown[0];
    if (!oldest) return Promise.resolve(false);

    const existing = activeOlderRead.current;
    if (existing) {
      if (existing.sessionID === sessionID && existing.generation === currentScope.generation && existing.anchorID === oldest.id) {
        return existing.promise;
      }
      if (existing.sessionID === sessionID && existing.generation === currentScope.generation) {
        return existing.promise;
      }
      existing.controller.abort();
      activeOlderRead.current = undefined;
    }

    const generation = currentScope.generation;
    const controller = new AbortController();
    const signal = AbortSignal.any([currentScope.signal, controller.signal, AbortSignal.timeout(8000)]);

    setPagination((prev) => prev.sessionID === sessionID ? { ...prev, loadingOlder: true, olderError: "" } : prev);

    const promise = api.messagesAround(sessionID, oldest.id, signal, historyPageLimit)
      .then((window) => {
        if (signal.aborted || scope.current?.id !== sessionID || scope.current.generation !== generation) {
          return false;
        }
        const liveState = latest.current;
        const currentAnchor = liveState.activeAnchor;
        if (currentAnchor && !currentAnchor.contiguous) {
          const result = prependOlderPage({
            current: currentAnchor.messages,
            anchorID: oldest.id,
            page: window,
            limit: historyPageLimit,
          });
          const nowContiguous = overlaps(liveState.history.messages, result.messages);
          setAnchor({
            ...currentAnchor,
            messages: result.messages,
            contiguous: nowContiguous,
          });
          setPagination((prev) => prev.sessionID === sessionID ? {
            ...prev,
            hasMoreOlder: result.hasMoreOlder,
            pagedOlder: true,
            loadingOlder: false,
            olderError: "",
          } : prev);
          return result.addedCount > 0;
        }

        const currentCombined = mergeMessagesBySeq(
          liveState.pagination.sessionID === sessionID ? liveState.pagination.olderMessages : [],
          displayedHistory(liveState.history.messages, currentAnchor),
        );
        const result = prependOlderPage({
          current: currentCombined,
          anchorID: oldest.id,
          page: window,
          limit: historyPageLimit,
        });
        setPagination((prev) => prev.sessionID === sessionID ? {
          ...prev,
          olderMessages: result.messages,
          hasMoreOlder: result.hasMoreOlder,
          pagedOlder: true,
          loadingOlder: false,
          olderError: "",
        } : prev);
        return result.addedCount > 0;
      })
      .catch((failure: unknown) => {
        if (controller.signal.aborted || currentScope.signal.aborted || scope.current?.id !== sessionID || scope.current?.generation !== generation) {
          return false;
        }
        // A timeout belongs to the current page and must leave a retryable error, not a permanent spinner.
        // An archived session or removed message anchor returns 404: treat as no further history rather than looping.
        if (failure instanceof APIError && failure.status === 404) {
          setPagination((prev) => prev.sessionID === sessionID ? {
            ...prev,
            hasMoreOlder: false,
            loadingOlder: false,
            olderError: "",
          } : prev);
          return false;
        }
        if (isConnectionFailure(failure)) reportFailure();
        const reason = errorMessage(failure);
        setPagination((prev) => prev.sessionID === sessionID ? {
          ...prev,
          loadingOlder: false,
          olderError: reason,
        } : prev);
        return false;
      })
      .finally(() => {
        if (activeOlderRead.current?.controller === controller) {
          activeOlderRead.current = undefined;
        }
      });

    activeOlderRead.current = { sessionID, generation, anchorID: oldest.id, controller, promise };
    return promise;
  }, [sessionID, isPaused, reportFailure]);

  /** Changes one message in every loaded window; a deleted one stays as it is. */
  const updateMessage = useCallback((id: string, messageID: string, change: (message: Message) => Message) => {
    const update = (message: Message) => message.id === messageID && !message.deleted ? change(message) : message;
    setHistory((previous) => previous.loadedFor && previous.loadedFor !== id ? previous
      : { ...previous, messages: previous.messages.map(update) });
    setPagination((previous) => previous.sessionID === id
      ? { ...previous, olderMessages: previous.olderMessages.map(update) }
      : previous);
    setAnchor((previous) => previous?.sessionID === id ? updateAnchored(previous, update) : previous);
  }, []);

  function applyReactions(id: string, messageID: string, reactions: MessageReaction[]) {
    updateMessage(id, messageID, (message) => ({ ...message, reactions }));
  }

  /** Shows the reaction at once, then the service's result; a failure puts the earlier ones back. */
  async function reactToMessage(messageID: string, emoji: string) {
    const current = scope.current;
    if (!sessionID || !current || current.id !== sessionID || isPaused()) return;
    const { signal, generation } = current;
    const before = messages.find(({ id }) => id === messageID)?.reactions ?? [];
    applyReactions(sessionID, messageID, [...before.filter(({ actor }) => actor !== "user"), ...(emoji ? [{ actor: "user" as const, emoji }] : [])]);
    try {
      const receipt = await api.messageReaction(sessionID, messageID, emoji, AbortSignal.any([signal, AbortSignal.timeout(5000)]));
      if (signal.aborted || scope.current?.generation !== generation) return;
      if (!Array.isArray(receipt?.reactions)) throw new Error("服务未返回有效的表态。");
      // An in-flight history read may predate the write. Apply the receipt after it settles.
      await activeRead.current?.promise.catch(() => undefined);
      await activeOlderRead.current?.promise.catch(() => undefined);
      if (signal.aborted || scope.current?.generation !== generation) return;
      applyReactions(sessionID, messageID, receipt.reactions);
    } catch (failure) {
      if (signal.aborted) return;
      applyReactions(sessionID, messageID, before);
      if (!(failure instanceof APIError) || isConnectionFailure(failure)) {
        await activeRead.current?.promise.catch(() => undefined);
        if (!signal.aborted) void refresh(AbortSignal.any([signal, AbortSignal.timeout(5000)])).catch(() => undefined);
      }
      if (!signal.aborted) throw failure;
    }
  }

  /** Deletes a user message or an independent delivery. The tombstone applies to every window of this session. */
  async function deleteMessage(messageID: string) {
    const current = scope.current;
    if (!sessionID || !current || current.id !== sessionID || isPaused()) return;
    const { signal, generation } = current;
    try {
      await api.deleteMessage(sessionID, messageID, AbortSignal.any([signal, AbortSignal.timeout(8000)]));
    } catch (failure) {
      if (signal.aborted) return;
      if (isConnectionFailure(failure)) reportFailure();
      throw failure;
    }
    if (signal.aborted || scope.current?.generation !== generation) return;
    setDeletedMessageIDs((previous) => previous.has(messageID) ? previous : new Set([...previous, messageID]));
  }

  /**
   * Makes `messageID` part of the rendered transcript using a window read with `?around=`.
   * The window is placed against the currently loaded messages of this session only.
   */
  function anchorAt(targetSessionID: string, messageID: string, window: Message[]): LocateOutcome {
    if (!sessionID || targetSessionID !== sessionID || latest.current.history.loadedFor !== sessionID) return "missing";
    if (latest.current.messages.some((message) => message.id === messageID)) return "loaded";
    if (latest.current.history.messages.some((message) => message.id === messageID)) {
      setAnchor(undefined);
      return "loaded";
    }
    const baseMessages = mergeMessagesBySeq(
      latest.current.pagination.sessionID === sessionID ? latest.current.pagination.olderMessages : [],
      latest.current.history.messages,
    );
    const next = anchorHistory(sessionID, messageID, baseMessages, window);
    if (!next) return "missing";
    activeOlderRead.current?.controller.abort();
    activeOlderRead.current = undefined;
    setAnchor(next);
    setPagination((prev) => prev.sessionID === sessionID ? {
      ...prev,
      hasMoreOlder: true,
      loadingOlder: false,
      olderError: "",
    } : prev);
    return next.contiguous ? "anchored" : "history";
  }

  const returnToLatest = useCallback(() => {
    activeOlderRead.current?.controller.abort();
    activeOlderRead.current = undefined;
    setAnchor(undefined);
    setPagination((prev) => prev.sessionID === sessionID ? {
      sessionID,
      olderMessages: [],
      hasMoreOlder: latest.current.history.messages.length >= historyPageLimit,
      pagedOlder: false,
      loadingOlder: false,
      olderError: "",
    } : prev);
  }, [sessionID]);

  function retry() {
    if (!sessionID || retryRequest.current) return;
    const controller = new AbortController();
    retryRequest.current = controller;
    setRetryingSession(sessionID);
    void scope.current?.restore(AbortSignal.any([controller.signal, AbortSignal.timeout(5000)]))
      .catch(() => { if (!controller.signal.aborted) reportFailure(); }).finally(() => {
        if (retryRequest.current !== controller) return;
        retryRequest.current = undefined;
        setRetryingSession(undefined);
      });
  }

  useLayoutEffect(() => {
    setHistory(empty);
    setDeletedMessageIDs(new Set());
    setAnchor(undefined);
    setPagination(emptyPagination);
    updateRows(noReplyRows);
    liveWork.current = [];
    setWork({ sessionID, items: [] });
    setConnected(false);
    setError("");
    setLoading(Boolean(sessionID));
    voiceMutationEpoch.current = 0;
    if (!sessionID) return;
    const generation = ++scopeGeneration.current;
    const controller = new AbortController();
    let disconnect: (() => void) | undefined;
    let cursor = 0;
    let started = false;
    let refreshTimer: number | undefined;
    // Turns that ended long ago would show as running for a moment, so a replay is shown only by its outcome.
    let replaying = false;
    let replayTimer: number | undefined;

    function updateRows(next: ReplyRows) {
      liveRows.current = next;
      setReplyRows(next);
    }

    function newestLoaded() {
      return latest.current.history.messages.reduce((max, message) => Math.max(max, message.seq), 0);
    }

    function refreshSoon() {
      if (refreshTimer !== undefined) return;
      refreshTimer = window.setTimeout(() => {
        refreshTimer = undefined;
        const { unread } = liveRows.current;
        void refresh(controller.signal).then(() => {
          if (controller.signal.aborted) return;
          if (Object.keys(unread).length > 0) updateRows(answersRead(liveRows.current, unread));
        }).catch(() => undefined);
      }, 40);
    }

    function endReplay() {
      window.clearTimeout(replayTimer);
      if (!replaying) return;
      replaying = false;
      setWork({ sessionID: id, items: liveWork.current });
    }

    function awaitReplayEnd() {
      window.clearTimeout(replayTimer);
      replayTimer = window.setTimeout(endReplay, replayQuietTime);
    }

    function receive(event: SproutEvent) {
      cursor = event.seq;
      if (replaying) awaitReplayEnd();
      if (event.type === "app.updated") return; // Observed by the matching card or app page.
      const content = event.type === "message.created" || event.type === "message.updated";
      const message = content ? parseEventMessage(event.data) : undefined;
      const tracked = trackWork(liveWork.current, event, message, id);
      if (tracked !== liveWork.current) {
        liveWork.current = tracked;
        if (!replaying) setWork({ sessionID: id, items: tracked });
      }
      // The history read already has everything up to its newest message.
      if (replaying && event.seq <= newestLoaded()) return;
      if (event.type === "message.deleted" && event.data && typeof event.data === "object" && "messageId" in event.data
        && typeof event.data.messageId === "string") {
        const deletedID = event.data.messageId;
        setDeletedMessageIDs((previous) => previous.has(deletedID) ? previous : new Set([...previous, deletedID]));
      }
      if (content && !message) {
        refreshSoon();
        return;
      }
      // Reactions and card text change without a new transcript revision.
      const shownRevision = message && latest.current.messages.find((item) => item.id === message.id)?.voice?.revision;
      if (message && event.type === "message.updated" && (!message.voice || message.voice.revision === shownRevision)) {
        // A history read already on its way may predate the change.
        void Promise.allSettled([activeRead.current?.promise, activeOlderRead.current?.promise]).then(() => {
          if (controller.signal.aborted) return;
          const assistantEmoji = (reactions?: MessageReaction[]) => reactions?.find(({ actor }) => actor === "assistant")?.emoji;
          const shown = latest.current.messages.find((item) => item.id === message.id);
          const emoji = assistantEmoji(message.reactions);
          if (!replaying && shown && emoji && emoji !== assistantEmoji(shown.reactions)) expectReactionBurst(message.id);
          updateMessage(id, message.id, () => message);
        });
        return;
      }
      if (message?.voice) {
        const transcript = message;
        if (transcript.deleted) {
          setDeletedMessageIDs((previous) => previous.has(transcript.id) ? previous : new Set([...previous, transcript.id]));
        }
        voiceMutationEpoch.current += 1;
        const deleted = latest.current.deletedMessageIDs;
        const allowInsertBelowOldest = latest.current.pagination.sessionID === id
          ? !latest.current.pagination.hasMoreOlder
          : latest.current.history.messages.length < historyPageLimit;
        setHistory((previous) => {
          if (previous.loadedFor && previous.loadedFor !== id) return previous;
          const nextMessages = upsertVoiceTranscript(previous.messages, transcript, deleted, {
            allowInsertBelowOldest,
            insertIfMissing: true,
          });
          return nextMessages === previous.messages && previous.loadedFor === id
            ? previous
            : { messages: nextMessages, loadedFor: id };
        });
        setPagination((previous) => {
          if (previous.sessionID !== id || !previous.olderMessages.length) return previous;
          const nextOlder = upsertVoiceTranscript(previous.olderMessages, transcript, deleted, {
            insertIfMissing: false,
          });
          return nextOlder === previous.olderMessages ? previous : { ...previous, olderMessages: nextOlder };
        });
        setAnchor((previous) => {
          if (!previous || previous.sessionID !== id) return previous;
          const nextAnchored = upsertVoiceTranscript(previous.messages, transcript, deleted, {
            insertIfMissing: false,
          });
          return nextAnchored === previous.messages ? previous : { ...previous, messages: nextAnchored };
        });
        return;
      }
      if (event.workId && message?.role === "assistant" && event.seq > newestLoaded()) {
        updateRows(answerRow(liveRows.current, message.id, event.workId));
      }
      // Turn state is tracked locally; only new content needs the history again.
      if (event.type === "work.queued" || event.type === "work.running") return;
      refreshSoon();
    }

    function close() {
      disconnect?.();
      disconnect = undefined;
      window.clearTimeout(refreshTimer);
      refreshTimer = undefined;
      window.clearTimeout(replayTimer);
    }

    const id = sessionID;
    async function restore(signal: AbortSignal) {
      started = true;
      const operation = AbortSignal.any([signal, controller.signal]);
      let snapshot: History | undefined;
      try {
        snapshot = await refresh(operation);
      } catch (failure) {
        if (controller.signal.aborted) return;
        setLoading(false);
        if (operation.aborted || isConnectionFailure(failure)) throw failure;
        return;
      }
      operation.throwIfAborted();
      if (!cursor && snapshot) cursor = snapshot.eventCursor ?? replayStart(snapshot.messages);
      replaying = true;
      setLoading(false);
      close();
      await new Promise<void>((resolve, reject) => {
        let settled = false;
        let opened: number | undefined;
        const stop = streamConversationEvents(id, cursor, receive, (connected) => {
          if (controller.signal.aborted) return;
          setConnected(connected);
          if (connected) {
            if (replaying) awaitReplayEnd();
            opened = window.setTimeout(() => {
              settled = true;
              operation.removeEventListener("abort", disconnectStream);
              resolve();
            }, streamSettleTime);
          } else {
            disconnectStream();
            if (settled) reportFailure();
          }
        });
        function disconnectStream() {
          window.clearTimeout(opened);
          stop();
          operation.removeEventListener("abort", disconnectStream);
          reject(new ConnectionError("实时连接已断开。"));
        }
        disconnect = disconnectStream;
        operation.addEventListener("abort", disconnectStream, { once: true });
      });
    }

    function ensure() {
      if (started) return;
      const accepted = takeAcceptedSession(id);
      const initial = AbortSignal.any([controller.signal, AbortSignal.timeout(5000)]);
      if (isPaused()) {
        // A confirmed send can introduce a new session while its inventory is unavailable.
        if (accepted) void refresh(initial).catch(() => undefined).finally(() => {
          if (!controller.signal.aborted) setLoading(false);
        });
        return;
      }
      void restore(initial).catch(() => { if (!controller.signal.aborted) reportFailure(); });
    }
    scope.current = { id, generation, signal: controller.signal, close, ensure, restore };

    return () => {
      controller.abort();
      activeOlderRead.current?.controller.abort();
      activeOlderRead.current = undefined;
      fetchEpoch.current++;
      activeRead.current = undefined;
      scope.current = undefined;
      retryRequest.current?.abort();
      retryRequest.current = undefined;
      close();
    };
  }, [sessionID, refresh, isPaused, reportFailure, takeAcceptedSession]);

  useEffect(() => {
    if (paused) {
      scope.current?.close();
      setConnected(false);
    }
    scope.current?.ensure();
  }, [paused, sessionID]);

  const restore = useCallback(async (signal: AbortSignal) => { await scope.current?.restore(signal); }, []);

  const historical = Boolean(activeAnchor && !activeAnchor.contiguous);
  const currentPag = pagination.sessionID === sessionID ? pagination : emptyPagination;

  return {
    ...history,
    work: work.sessionID === sessionID ? work.items : [],
    messages,
    deletedMessageIDs,
    historical,
    hasMoreOlder: currentPag.hasMoreOlder,
    pagedOlder: currentPag.pagedOlder,
    loadingOlder: currentPag.loadingOlder,
    olderError: currentPag.olderError,
    loadOlder,
    anchorAt,
    returnToLatest,
    replyRows,
    connected,
    // The render that first names a session comes before the effect above starts reading it.
    loading: loading || work.sessionID !== sessionID,
    error,
    refresh,
    restore,
    retry,
    reactToMessage: !paused && !historical ? reactToMessage : undefined,
    deleteMessage: !paused ? deleteMessage : undefined,
    retrying: Boolean(sessionID && retryingSession === sessionID),
  };
}
