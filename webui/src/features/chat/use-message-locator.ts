import { useLayoutEffect, useMemo, useRef, useState } from "react";
import type { RefObject } from "react";
import { APIError, api } from "@/client/api";
import type { Message, Session } from "@/client/api";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { historyPageLimit } from "./anchored-history";
import type { LocateOutcome, useConversation } from "./use-conversation";
import type { ActiveConversation } from "./use-message-queue";
import type { useTranscriptScroll } from "./use-transcript-scroll";

/** A message to scroll to and highlight, from sidebar search. `window` is the `?around=` read, when one was needed. */
export type LocateTarget = { id: number; sessionID: string; messageID: string; window?: Message[] };

const replyHighlightDuration = 1600;

/** The message being revealed or highlighted. Its row stays mounted, as does the one with an open menu. */
export function useRevealTarget() {
  const [highlightedReplySource, setHighlightedReplySource] = useState<string>();
  const [reveal, setReveal] = useState<{ id: number; messageID: string; fromSearch: boolean }>();
  const [activeMenuKey, setActiveMenuKey] = useState<string>();

  const pinnedKeys = useMemo(() => {
    const set = new Set<string>();
    if (activeMenuKey) set.add(activeMenuKey);
    if (reveal?.messageID) set.add(reveal.messageID);
    if (highlightedReplySource) set.add(highlightedReplySource);
    return set;
  }, [activeMenuKey, reveal?.messageID, highlightedReplySource]);

  return { reveal, setReveal, highlightedReplySource, setHighlightedReplySource, setActiveMenuKey, pinnedKeys };
}

/** Finds a message by id, reading its page of history when needed, then centres and highlights it. */
export function useMessageLocator({ session, conversation, recovery, target: { reveal, setReveal, setHighlightedReplySource, setActiveMenuKey }, scroll,
  activeConversation, mounted, locateTarget, onLocateSettled }: {
  session?: Session;
  conversation: ReturnType<typeof useConversation>;
  recovery: ReturnType<typeof useConnectionRecovery>;
  target: ReturnType<typeof useRevealTarget>;
  scroll: ReturnType<typeof useTranscriptScroll>;
  activeConversation: ActiveConversation;
  mounted: RefObject<boolean>;
  locateTarget?: LocateTarget;
  onLocateSettled?: (id: number, outcome: LocateOutcome) => void;
}) {
  const { messages, refresh } = conversation;
  const [referenceNotice, setReferenceNotice] = useState("");
  const [locatingReference, setLocatingReference] = useState(false);
  const [searchHighlight, setSearchHighlight] = useState(false);
  const revealSeq = useRef(0);
  const referenceLookup = useRef<{ id: number; controller: AbortController }>(undefined);
  const placedTarget = useRef<number>(undefined);
  const replyHighlightTimer = useRef<number>(undefined);

  useLayoutEffect(() => () => {
    referenceLookup.current?.controller.abort();
    window.clearTimeout(replyHighlightTimer.current);
  }, []);

  useLayoutEffect(() => {
    referenceLookup.current?.controller.abort();
    referenceLookup.current = undefined;
    setLocatingReference(false);
    setReferenceNotice("");
    setActiveMenuKey(undefined);
  }, [session?.id, refresh]);

  // Place a search target once this session's history has been read, then reveal it after render.
  useLayoutEffect(() => {
    const target = locateTarget;
    if (!target || !session || placedTarget.current === target.id || target.sessionID !== session.id
      || conversation.loadedFor !== session.id) return;
    placedTarget.current = target.id;
    const outcome = conversation.anchorAt(session.id, target.messageID, target.window ?? []);
    if (outcome === "missing") {
      setReferenceNotice("原消息已删除或不在可读取的历史中。");
    } else {
      setReferenceNotice("");
      scroll.release();
      setReveal({ id: ++revealSeq.current, messageID: target.messageID, fromSearch: true });
    }
    onLocateSettled?.(target.id, outcome);
  }, [locateTarget, session, conversation.loadedFor, messages]);

  useLayoutEffect(() => {
    if (!reveal) return;
    if (revealMessage(reveal.messageID, reveal.fromSearch)) {
      setReveal(undefined);
      return;
    }
    // If the target is in the virtualized timeline, move the viewport near its offset so the window mounts it.
    const index = scroll.keyToIndex.get(reveal.messageID);
    if (index !== undefined) scroll.centre(index);
  }, [reveal, messages, scroll.keyToIndex, scroll.virtualLayout, scroll.virtualWindow.renderedIndices]);

  /** Centers a rendered message and gives it the short blue highlight. */
  function revealMessage(id: string, fromSearch = false) {
    const panel = scroll.scrollPanel.current;
    const original = panel?.ownerDocument.getElementById(`message-${id}`);
    if (!panel || !original || !panel.contains(original)) return false;
    scroll.centre(original);
    setHighlightedReplySource(id);
    setSearchHighlight(fromSearch);
    // A newer highlight owns the timer, so an earlier one cannot end it early.
    window.clearTimeout(replyHighlightTimer.current);
    replyHighlightTimer.current = window.setTimeout(() => setHighlightedReplySource(undefined), replyHighlightDuration);
    return true;
  }

  async function locateMessageReference(targetMessageID: string) {
    if (revealMessage(targetMessageID, false)) {
      setReferenceNotice("");
      return;
    }
    if (scroll.keyToIndex.has(targetMessageID)) {
      setReferenceNotice("");
      scroll.release();
      setReveal({ id: ++revealSeq.current, messageID: targetMessageID, fromSearch: false });
      return;
    }
    if (!session || session.archived || recovery.isPaused()) {
      setReferenceNotice("原消息不在当前已加载的历史中。");
      return;
    }
    referenceLookup.current?.controller.abort();
    const requestID = ++revealSeq.current;
    const controller = new AbortController();
    referenceLookup.current = { id: requestID, controller };
    const targetSessionID = session.id;
    setLocatingReference(true);
    setReferenceNotice("");
    try {
      const window = await api.messagesAround(
        targetSessionID,
        targetMessageID,
        AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]),
        historyPageLimit,
      );
      if (controller.signal.aborted || !mounted.current || activeConversation.current.id !== targetSessionID) return;
      const outcome = conversation.anchorAt(targetSessionID, targetMessageID, window);
      if (outcome === "missing") {
        setReferenceNotice("原消息已删除或不在可读取的历史中。");
        return;
      }
      scroll.release();
      setReveal({ id: requestID, messageID: targetMessageID, fromSearch: false });
    } catch (failure) {
      if (controller.signal.aborted || !mounted.current || activeConversation.current.id !== targetSessionID) return;
      setReferenceNotice(
        failure instanceof APIError && (failure.status === 404 || failure.status === 410)
          ? "原消息已删除或不在可读取的历史中。"
          : "暂时无法读取原消息，请稍后重试。",
      );
    } finally {
      if (referenceLookup.current?.id === requestID) {
        referenceLookup.current = undefined;
        if (mounted.current) setLocatingReference(false);
      }
    }
  }

  return { referenceNotice, locatingReference, searchHighlight, locateMessageReference };
}
