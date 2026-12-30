import { assistantStatusPath, base, sessionPath } from "./http.ts";
import type { AssistantStatus, FeedEvent, GoalUpdate, Identity, PanelEvent, SproutEvent } from "./types.ts";

// A conversation can contain several cards alongside the settings sheet.
const connectorObservers = new Set<() => void>();

let stopConnectorUpdates: (() => void) | undefined;

export function streamConnectorUpdates(invalidate: () => void) {
  connectorObservers.add(invalidate);
  stopConnectorUpdates ??= watchConnectors(() => connectorObservers.forEach(fn => fn()));
  return () => {
    connectorObservers.delete(invalidate);
    if (connectorObservers.size === 0) {
      stopConnectorUpdates?.();
      stopConnectorUpdates = undefined;
    }
  };
}

function watchConnectors(invalidate: () => void) {
  const stream = new EventSource(base + "/connectors/events");
  function readFrame(event: MessageEvent<string>) {
    try {
      const frame = JSON.parse(event.data);
      if (Number.isSafeInteger(frame?.revision) && frame.revision >= 0) invalidate();
    } catch {
      // Ignore invalid hints. The next successful read remains authoritative.
    }
  }
  stream.addEventListener("connectors.ready", readFrame);
  stream.addEventListener("connectors.updated", readFrame);
  return () => stream.close();
}

export function streamAssistantStatus(
  id: string,
  receive: (status: AssistantStatus, revision: string) => void,
  onDisconnect: (closed: boolean) => void,
) {
  const stream = new EventSource(base + assistantStatusPath(id) + "/events");
  stream.addEventListener("assistant.status", (event: MessageEvent<string>) => {
    try {
      receive(JSON.parse(event.data), event.lastEventId);
    } catch {
      // A malformed event must not replace the current snapshot.
    }
  });
  stream.onerror = () => onDisconnect(stream.readyState === EventSource.CLOSED);
  return () => stream.close();
}

export function streamIdentity(receive: (identity: Identity) => void, refresh: () => void) {
  const stream = new EventSource(base + "/assistant/identity/events");
  stream.onopen = refresh;
  stream.addEventListener("identity.updated", (event: MessageEvent<string>) => {
    try {
      const data = JSON.parse(event.data) as Identity;
      if (typeof data?.name === "string" && Number.isSafeInteger(data?.avatar?.revision)) receive(data);
    } catch {
      // Ignore unexpected frames without replacing the visible identity.
    }
  });
  return () => stream.close();
}

export function streamSkins(receive: (revision: number) => void, refresh: () => void) {
  const stream = new EventSource(base + "/skins/events");
  stream.onopen = refresh;
  stream.addEventListener("skins.updated", (event: MessageEvent<string>) => {
    try {
      const { revision } = JSON.parse(event.data) as { revision: number };
      if (Number.isSafeInteger(revision)) receive(revision);
    } catch {
      // The next event or connection reads the list again.
    }
  });
  return () => stream.close();
}

export function streamFeed(after: number, receive: (event: FeedEvent) => void, onOpen: () => void) {
  const stream = new EventSource(base + `/feed/events?afterSeq=${after}`);
  let revision = after;
  stream.addEventListener("feed.updated", (message: MessageEvent<string>) => {
    try {
      const value = JSON.parse(message.data) as FeedEvent;
      if (!value || !Number.isSafeInteger(value.revision) || value.revision <= revision || typeof value.kind !== "string") return;
      revision = value.revision;
      receive(value);
    } catch { /* A malformed event cannot update the Feed. */ }
  });
  stream.onopen = onOpen;
  return () => stream.close();
}

export function streamSessionList(after: number, receive: (revision: number) => void, onOpen: () => void, onError: () => void) {
  const source = new EventSource(base + `/sessions/events?afterSeq=${after}`);
  let cursor = after;
  source.addEventListener("session.changed", (event: MessageEvent<string>) => {
    const revision = Number(event.lastEventId);
    if (Number.isSafeInteger(revision) && revision > cursor) {
      cursor = revision;
      receive(revision);
    }
  });
  source.onopen = onOpen;
  source.onerror = onError;
  return () => source.close();
}

const panelEvents: PanelEvent["kind"][] = ["activity.updated", "approval.updated", "browser.updated", "session.renamed", "session.archive_changed", "session.deleted", "mailbox.updated", "mailbox.thread_updated"];

/**
 * What changed in the panel's lists, in every chat. The browser resumes with Last-Event-ID by itself; `closed` reports
 * a stream the service refused (for example a cursor it can no longer resume), which needs a fresh list.
 */
export function streamPanel(after: number, receive: (event: PanelEvent) => void, connection: (state: "open" | "retrying" | "closed") => void) {
  const source = new EventSource(base + `/activity/events?afterSeq=${after}`);
  for (const kind of panelEvents) {
    source.addEventListener(kind, (message: MessageEvent<string>) => {
      try {
        const event = JSON.parse(message.data) as PanelEvent;
        if (Number.isSafeInteger(event?.seq) && typeof event.sessionId === "string") receive({ ...event, kind });
      } catch {
        // An invalid frame is ignored; the next frame or a refresh will reconcile.
      }
    });
  }
  source.onopen = () => connection("open");
  source.onerror = () => connection(source.readyState === EventSource.CLOSED ? "closed" : "retrying");
  return () => source.close();
}

/** The assistant's calls. `voice=1` tells the service that this page can answer while the stream is open. */
export function streamIncomingCalls(after: number, receive: (id: string, seq: number) => void, onClosed: () => void) {
  const source = new EventSource(base + `/activity/events?voice=1&afterSeq=${after}`);
  const read = (message: MessageEvent<string>) => {
    try {
      const event = JSON.parse(message.data) as { seq?: number; incomingId?: string };
      if (Number.isSafeInteger(event?.seq) && typeof event.incomingId === "string") receive(event.incomingId, event.seq!);
    } catch {
      // An invalid frame is ignored; a ringing call is also polled.
    }
  };
  source.addEventListener("voice.incoming", read);
  source.addEventListener("voice.incoming_ended", read);
  source.onerror = () => { if (source.readyState === EventSource.CLOSED) onClosed(); };
  return () => source.close();
}

export function streamGoalUpdates(after: number, receive: (update: GoalUpdate) => void, reconnect: () => void) {
  const source = new EventSource(base + `/goals/events?afterSeq=${after}`);
  let cursor = after;
  let disconnected = false;
  source.addEventListener("goal.updated", (event: MessageEvent<string>) => {
    try {
      const update: GoalUpdate = JSON.parse(event.data);
      if (update && Number.isSafeInteger(update.seq) && update.seq > cursor && typeof update.sessionId === "string"
          && update.sessionId && typeof update.goalId === "string" && update.goalId) {
        cursor = update.seq;
        receive(update);
      }
    } catch {
      // A malformed frame must not replace the last confirmed revision.
    }
  });
  source.onerror = () => { disconnected = true; };
  source.onopen = () => {
    if (!disconnected) return;
    disconnected = false;
    reconnect();
  };
  return () => source.close();
}

/** Reports the newest revision of a list that is read again as a whole. */
function streamRevisions(path: string, name: string, ids: string[], after: number, update: (revision: number) => void, reconnect: () => void) {
  const source = new EventSource(base + `${path}?afterSeq=${after}`);
  let revision = after;
  let disconnected = false;
  source.addEventListener(name, (event: MessageEvent<string>) => {
    try {
      const item = JSON.parse(event.data);
      if (!item || !Number.isSafeInteger(item.seq) || item.seq <= revision
          || ids.some((id) => typeof item[id] !== "string" || !item[id])) return;
      revision = item.seq;
      update(revision);
    } catch {
      // Keep the last valid cursor when a frame cannot be read.
    }
  });
  source.onerror = () => { disconnected = true; };
  source.onopen = () => {
    if (!disconnected) return;
    disconnected = false;
    reconnect();
  };
  return () => source.close();
}

export const streamTaskDirectoryUpdates = (after: number, update: (revision: number) => void, reconnect: () => void) =>
  streamRevisions("/tasks/events", "task.updated", ["sessionId", "taskId"], after, update, reconnect);

export const streamWatcherUpdates = (after: number, update: () => void) =>
  streamRevisions("/watchers/events", "watcher.updated", ["id"], after, update, update);

/** Follows one chat. Every frame arrives as an unnamed message; what happened is in `type`. */
export function streamEventsFor(
  id: string,
  after: number,
  receive: (event: SproutEvent) => void,
  onConnection: (connected: boolean) => void,
) {
  const source = new EventSource(base + sessionPath(id) + `/events?afterSeq=${after}`);
  let cursor = after;
  source.addEventListener("message", (event: MessageEvent<string>) => {
    try {
      const item: SproutEvent = JSON.parse(event.data);
      if (Number.isSafeInteger(item.seq) && item.seq > cursor && typeof item.type === "string") {
        cursor = item.seq;
        receive(item);
      }
    } catch {
      // An invalid frame does not advance the cursor.
    }
  });
  source.onopen = () => onConnection(true);
  source.onerror = () => onConnection(false);
  return () => source.close();
}

const conversationObservers = new Map<string, Set<{
  receive: (event: SproutEvent) => void;
  connection: (connected: boolean) => void;
}>>();

export function observeConversationEvents(id: string, receive: (event: SproutEvent) => void, connection: (connected: boolean) => void) {
  const observers = conversationObservers.get(id) ?? new Set();
  const listener = { receive, connection };
  observers.add(listener);
  conversationObservers.set(id, observers);
  return () => {
    observers.delete(listener);
    if (!observers.size) conversationObservers.delete(id);
  };
}

// The server routes preview readiness to chats containing the reference.
// Reuse the chat stream so a long transcript never opens one stream per card.
export function observeAppPreview(sessionID: string, appID: string, refresh: () => void) {
  let disconnected = false;
  return observeConversationEvents(sessionID, (event) => {
    if (event.type === "app.updated" && event.data && typeof event.data === "object"
        && "appId" in event.data && event.data.appId === appID) refresh();
  }, (connected) => {
    if (connected && disconnected) refresh();
    disconnected = !connected;
  });
}

export function streamConversationEvents(id: string, after: number, receive: (event: SproutEvent) => void, connection: (connected: boolean) => void) {
  return streamEventsFor(id, after, (event) => {
    receive(event);
    conversationObservers.get(id)?.forEach((observer) => observer.receive(event));
  }, (connected) => {
    connection(connected);
    conversationObservers.get(id)?.forEach((observer) => observer.connection(connected));
  });
}
