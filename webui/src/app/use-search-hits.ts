import { useCallback, useEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { Message, MessageSearchHit, Session } from "@/client/api";
import type { useConversation } from "@/features/chat/use-conversation";
import type { LocateTarget } from "@/features/chat/use-message-locator";
import { messageSearchHitKey } from "@/features/sessions/search-results";
import { useMessageSearch } from "@/features/sessions/use-message-search";

/** Searches messages and opens a hit in its conversation. */
export function useSearchHits({ conversation, selection, remember, selectSession, cancelAppOpening, closeAppView, showChat }: {
  conversation: ReturnType<typeof useConversation>;
  selection: { currentID?: string; sideChatDraft?: string; sessions: Session[] };
  remember: (session: Session, adopt?: boolean) => void;
  selectSession: (id: string) => void;
  cancelAppOpening: () => void;
  closeAppView: (id: string) => void;
  /** Brings the messages into view when another page covers them. */
  showChat: () => void;
}) {
  const messageSearch = useMessageSearch(conversation.deletedMessageIDs);
  const [locateTarget, setLocateTarget] = useState<LocateTarget>();
  const [searchOpening, setSearchOpening] = useState<string>();
  const [searchNotice, setSearchNotice] = useState("");
  const searchOpen = useRef<{ id: number; controller: AbortController }>(undefined);
  const searchOpenCount = useRef(0);
  const latest = useRef(selection);
  latest.current = selection;
  const consumeLocateTarget = useCallback((id: number) => {
    setLocateTarget((target) => target?.id === id ? undefined : target);
  }, []);

  /** Stops reading a search hit, e.g. when the sidebar closes or the query changes. */
  const cancelSearchOpen = useCallback(() => {
    searchOpen.current?.controller.abort();
    searchOpen.current = undefined;
    setSearchOpening(undefined);
  }, []);

  /**
   * Opens a sidebar search hit. The message is read before the sidebar closes, so a deleted message
   * or a failed read is reported in place. Each open replaces the previous one; late replies are dropped.
   */
  async function openSearchHit(hit: MessageSearchHit, close: () => void) {
    cancelSearchOpen();
    const id = ++searchOpenCount.current;
    const controller = new AbortController();
    searchOpen.current = { id, controller };
    const isCurrent = () => searchOpen.current?.id === id && !controller.signal.aborted;
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]);
    setSearchNotice("");
    setSearchOpening(messageSearchHitKey(hit));
    try {
      let session = latest.current.sessions.find((item) => item.id === hit.sessionId);
      if (!session) {
        const list = await api.sessions(signal);
        if (!isCurrent()) return;
        session = list.find((item) => item.id === hit.sessionId);
        if (session) remember(session, false);
      }
      if (!session) {
        setSearchNotice("这条消息所在的对话已不可用。");
        return;
      }
      if (session.archived) {
        setSearchNotice("这条消息所在的对话已归档。");
        return;
      }
      let window: Message[] | undefined;
      const shown = latest.current.currentID === session.id && conversation.loadedFor === session.id
        && conversation.messages.some((message) => message.id === hit.messageId);
      if (!shown) {
        try {
          window = await api.messagesAround(session.id, hit.messageId, signal);
        } catch (failure) {
          if (!isCurrent()) return;
          setSearchNotice(failure instanceof APIError && (failure.status === 404 || failure.status === 410)
            ? "原消息已删除或不在可读取的历史中。" : "暂时无法读取原消息，请稍后重试。");
          return;
        }
        if (!isCurrent()) return;
        if (!window.some((message) => message.id === hit.messageId)) {
          setSearchNotice("原消息已删除或不在可读取的历史中。");
          return;
        }
      }
      const { currentID, sideChatDraft: draftOpen } = latest.current;
      if (currentID !== session.id || draftOpen) selectSession(session.id);
      if (session.kind === "app") {
        // A message inside an app opens that app's conversation.
        cancelAppOpening();
        closeAppView(session.id);
      }
      showChat();
      setLocateTarget({ id, sessionID: session.id, messageID: hit.messageId, window });
      close();
    } catch {
      if (isCurrent()) setSearchNotice("暂时无法读取对话列表，请稍后重试。");
    } finally {
      if (searchOpen.current?.id === id) {
        searchOpen.current = undefined;
        setSearchOpening(undefined);
      }
    }
  }

  useEffect(() => {
    cancelSearchOpen();
    setSearchNotice("");
  }, [messageSearch.query, cancelSearchOpen]);

  return { messageSearch, locateTarget, setLocateTarget, consumeLocateTarget, searchOpening, searchNotice, cancelSearchOpen, openSearchHit };
}
