import { useEffect, useState, useSyncExternalStore } from "react";
import { api } from "@/client/api";
import { createMessageSearch } from "./message-search";

/**
 * One search per page. The API base is fixed to this origin, so the state never
 * crosses services; it lives in memory only and outlives drawer and workspace remounts.
 */
export function useMessageSearch(deleted: ReadonlySet<string>) {
  const [search] = useState(() => createMessageSearch((term, signal) => api.searchMessages(term, signal)));

  useEffect(() => () => search.dispose(), [search]);

  const state = useSyncExternalStore(search.subscribe, search.getState, search.getState);
  return { ...state, hits: state.hits.filter((hit) => !deleted.has(hit.messageId)), setQuery: search.setQuery, cancel: search.cancel, refresh: search.refresh };
}

export type MessageSearchView = ReturnType<typeof useMessageSearch>;
