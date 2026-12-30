import { useEffect } from "react";

/** `POST /api/v1/server/reset` and the `reset.required` event. */
export interface ResetCursor {
  resetEpoch: number;
  resetAtMs: number;
}

/** The last reset this browser applied for the service it is served from (one origin, one service). */
export const resetEpochKey = "sprout.resetEpoch.v1";

/**
 * What a reported reset means here. Epochs start at 0 on a service that was never reset, so a browser that has not
 * applied one counts as 0: every later reset, including the first, is applied once; an older or equal one was
 * applied already.
 */
export function resetDecision(applied: number | undefined, incoming: number): "apply" | "ignore" {
  return incoming > (applied ?? 0) ? "apply" : "ignore";
}

export function readAppliedEpoch(storage: Pick<Storage, "getItem"> = localStorage) {
  try {
    const value = storage.getItem(resetEpochKey);
    const epoch = value === null ? NaN : Number(value);
    return Number.isSafeInteger(epoch) && epoch >= 0 ? epoch : undefined;
  } catch {
    return undefined;
  }
}

export function saveAppliedEpoch(epoch: number | undefined, storage: Pick<Storage, "setItem" | "removeItem"> = localStorage) {
  try {
    if (epoch === undefined) storage.removeItem(resetEpochKey);
    else storage.setItem(resetEpochKey, String(epoch));
  } catch { /* The next report is taken as a new baseline. */ }
}

/** Local copies of the assistant's content: pins, opened marks and aliases of library items. */
const localContentPrefixes = ["sprout.library.pins.v1:", "sprout.library.opened.v1", "sprout.library.alias.v1:"];

export function localContentKeys(keys: string[]) {
  return keys.filter((key) => localContentPrefixes.some((prefix) => key.startsWith(prefix)));
}

/** Clears this browser's copies of the reset assistant's content. Appearance and layout preferences stay. */
export function forgetLocalAssistantData() {
  try {
    const keys = Array.from({ length: localStorage.length }, (_, index) => localStorage.key(index) ?? "");
    for (const key of localContentKeys(keys)) localStorage.removeItem(key);
  } catch { /* Storage unavailable: nothing was kept there. */ }
  try { sessionStorage.clear(); } catch { /* As above. */ }
}

/**
 * Applies a completed reset: records its epoch, clears local copies and reloads, which drops every open request,
 * cached chat, file and feed state and draft, then enters through the normal cold start.
 */
export function applyAssistantReset(cursor: ResetCursor) {
  if (resetDecision(readAppliedEpoch(), cursor.resetEpoch) === "ignore") return;
  saveAppliedEpoch(cursor.resetEpoch);
  forgetLocalAssistantData();
  window.location.reload();
}

/**
 * Follows resets made from any device (`GET /api/v1/server/reset/events`). The stream lives as long as the page is
 * connected; a cursor the service rejects (its count started again) is dropped and the stream reopens.
 */
export function useAssistantResetWatch(active: boolean) {
  useEffect(() => {
    if (!active || typeof EventSource === "undefined") return;
    let source: EventSource | undefined;
    let timer: number | undefined;
    let ended = false;
    const url = () => {
      const epoch = readAppliedEpoch();
      return "/api/v1/server/reset/events" + (epoch === undefined ? "" : `?afterSeq=${epoch}`);
    };
    const open = () => {
      if (ended) return;
      const address = url();
      source = new EventSource(address);
      source.addEventListener("reset.required", (message: MessageEvent<string>) => {
        let cursor: ResetCursor;
        try { cursor = JSON.parse(message.data); } catch { return; }
        if (!Number.isSafeInteger(cursor?.resetEpoch)) return;
        if (resetDecision(readAppliedEpoch(), cursor.resetEpoch) === "apply") applyAssistantReset(cursor);
      });
      source.onerror = () => {
        if (source?.readyState !== EventSource.CLOSED) return;
        source = undefined;
        // A closed stream was refused: a 400 means the stored epoch is ahead of the service, so it is dropped.
        void fetch(address, { method: "GET", headers: { Accept: "text/event-stream" } }).then((response) => {
          if (response.status === 400) saveAppliedEpoch(undefined);
          void response.body?.cancel();
        }).catch(() => undefined).finally(() => {
          if (!ended) timer = window.setTimeout(open, 3000);
        });
      };
    };
    open();
    return () => {
      ended = true;
      source?.close();
      window.clearTimeout(timer);
    };
  }, [active]);
}
