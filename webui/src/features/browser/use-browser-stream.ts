import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { APIError, api, newRequestID } from "@/client/api";
import type { BrowserRun, BrowserStreamInput, BrowserStreamMode } from "@/client/api";
import { browserStreamProtocol, fitsHeader, matchesStreamRun, readStreamFocus, readStreamFrame } from "./browser-stream";
import type { StreamFocus, StreamPicture } from "./browser-stream";

type StreamStatus = "off" | "connecting" | "ready" | "fallback" | "denied";
type StreamNotice = { kind: "rejected" | "outcome_unknown"; code?: string };
export type StreamReceipt = {
  actionId: string;
  kind: BrowserStreamInput["kind"];
  focus?: StreamFocus;
};
type Connection = {
  id: number;
  socket: WebSocket;
  mode: BrowserStreamMode;
  ready: boolean;
  focusedInput: boolean;
  focus?: { value: StreamFocus; tabID: string; revision: number };
  consumedSequence: number;
  pending?: { id: string; kind: BrowserStreamInput["kind"]; tabID: string; revision: number };
  ackTimer?: number;
};

const retryDelays = [300, 900];
const timeout = 6000;

export function useBrowserStream({ sessionID, runID, mode, revision, requestFocusedInput, viewport, onFrame, onRun, onNotice, onDenied, onCopy, onReceipt, onFocusLost }: {
  sessionID: string;
  runID: string;
  mode?: BrowserStreamMode;
  revision: number;
  requestFocusedInput: boolean;
  /** The room for the page on this screen; the service gives the window this size. */
  viewport: () => { width: number; height: number } | undefined;
  onFrame: (frame: StreamPicture) => void;
  onRun: (run: BrowserRun) => void;
  onNotice: (notice: StreamNotice) => void;
  onDenied: () => void;
  onCopy: (text: string) => void;
  onReceipt: (receipt: StreamReceipt) => void;
  onFocusLost: (id: string) => void;
}) {
  const [status, setStatus] = useState<StreamStatus>("off");
  const [connectionID, setConnectionID] = useState<number>();
  const [pending, setPending] = useState(false);
  const [focusedInput, setFocusedInput] = useState(false);
  const [retry, setRetry] = useState(0);
  const generation = useRef(0);
  const current = useRef<Connection>(undefined);
  const callbacks = useRef({ viewport, onFrame, onRun, onNotice, onDenied, onCopy, onReceipt, onFocusLost });
  useLayoutEffect(() => {
    callbacks.current = { viewport, onFrame, onRun, onNotice, onDenied, onCopy, onReceipt, onFocusLost };
  }, [viewport, onFrame, onRun, onNotice, onDenied, onCopy, onReceipt, onFocusLost]);

  useEffect(() => {
    setConnectionID(undefined);
    setPending(false);
    setFocusedInput(false);
    if (!mode || typeof WebSocket === "undefined") {
      setStatus(mode ? "fallback" : "off");
      return;
    }
    const controller = new AbortController();
    let attempt = 0;
    let retryTimer: number | undefined;
    let startupTimer: number | undefined;

    function disconnect(connection?: Connection) {
      if (!connection) return;
      window.clearTimeout(connection.ackTimer);
      connection.socket.onmessage = null;
      connection.socket.onerror = null;
      connection.socket.onclose = null;
      connection.socket.onopen = null;
      connection.socket.close();
      if (connection.pending) callbacks.current.onNotice({ kind: "outcome_unknown" });
    }

    function failed(denied = false) {
      if (controller.signal.aborted) return;
      window.clearTimeout(startupTimer);
      const connection = current.current;
      current.current = undefined;
      disconnect(connection);
      setConnectionID(undefined);
      setPending(false);
      setFocusedInput(false);
      if (denied) {
        setStatus("denied");
        callbacks.current.onDenied();
      } else if (attempt < retryDelays.length) {
        setStatus("connecting");
        retryTimer = window.setTimeout(() => void connect(mode), retryDelays[attempt++]);
      } else {
        setStatus("fallback");
      }
    }

    async function connect(requestedMode: BrowserStreamMode | undefined) {
      if (!requestedMode || controller.signal.aborted) return;
      setStatus("connecting");
      try {
        const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(timeout)]);
        const { ticket } = await api.browserStreamTicket(sessionID, runID, requestedMode, signal, requestFocusedInput, callbacks.current.viewport());
        if (controller.signal.aborted) return;
        if (signal.aborted) { failed(); return; }
        if (typeof ticket !== "string" || !ticket || ticket.length > 1024) { failed(); return; }
        const url = new URL(api.browserStreamPath(sessionID, runID), window.location.href);
        url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
        const socket = new WebSocket(url, browserStreamProtocol);
        const connection: Connection = { id: ++generation.current, socket, mode: requestedMode, ready: false, focusedInput: false, consumedSequence: -1 };
        current.current = connection;
        socket.binaryType = "arraybuffer";
        startupTimer = window.setTimeout(() => failed(), timeout);
        let lastSequence = -1;
        let decoding = false;
        let queued: ReturnType<typeof readStreamFrame>;

        async function paint() {
          if (decoding) return;
          decoding = true;
          while (queued && current.current === connection) {
            const next = queued;
            queued = undefined;
            const url = URL.createObjectURL(next.image);
            const image = new Image();
            image.src = url;
            try {
              await image.decode();
              if (current.current === connection && fitsHeader(image.naturalWidth, image.naturalHeight, next.header)) {
                window.clearTimeout(startupTimer);
                setStatus("ready");
                callbacks.current.onFrame({ url, connectionID: connection.id, header: next.header });
                continue;
              }
            } catch { /* A malformed picture does not replace the previous frame. */ }
            URL.revokeObjectURL(url);
          }
          decoding = false;
        }

        socket.onopen = () => {
          if (current.current !== connection) return;
          if (socket.protocol !== browserStreamProtocol) { failed(); return; }
          try { socket.send(JSON.stringify({ type: "hello", ticket })); }
          catch { failed(); }
        };
        socket.onerror = () => { if (current.current === connection) failed(); };
        socket.onclose = (event) => { if (current.current === connection) failed(event.code === 1008); };
        socket.onmessage = (event: MessageEvent<string | ArrayBuffer>) => {
          if (current.current !== connection) return;
          if (event.data instanceof ArrayBuffer) {
            if (!connection.ready) return;
            const frame = readStreamFrame(event.data);
            if (!frame || frame.header.seq <= lastSequence) return;
            lastSequence = frame.header.seq;
            queued = frame;
            void paint();
            return;
          }
          if (typeof event.data !== "string" || event.data.length > 65536) return;
          let message: {
            type?: unknown; mode?: unknown; run?: unknown; actionId?: unknown; status?: unknown; code?: unknown;
            clipboardText?: unknown; focusedInput?: unknown; focus?: unknown; previousFocusId?: unknown;
          };
          try { message = JSON.parse(event.data); }
          catch { return; }
          if (message?.type === "ready" && !connection.ready && message.mode === requestedMode && matchesStreamRun(message.run, sessionID, runID)) {
            if (requestedMode === "control" && message.run.controller !== "user") { failed(true); return; }
            connection.ready = true;
            connection.focusedInput = requestFocusedInput && requestedMode === "control" && message.focusedInput === true;
            setFocusedInput(connection.focusedInput);
            setConnectionID(connection.id);
            callbacks.current.onRun(message.run);
          } else if (message?.type === "input_ack" && connection.pending && message.actionId === connection.pending.id
            && (message.status === "applied" || message.status === "rejected" || message.status === "outcome_unknown")) {
            const input = connection.pending;
            window.clearTimeout(connection.ackTimer);
            connection.pending = undefined;
            setPending(false);
            const run = matchesStreamRun(message.run, sessionID, runID) ? message.run : undefined;
            if (run) callbacks.current.onRun(run);
            if (connection.focusedInput) {
              const focus = message.status === "applied" && run?.controller === "user" && run.revision === input.revision
                ? readStreamFocus(message.focus) : undefined;
              connection.focus = focus ? { value: focus, tabID: input.tabID, revision: input.revision } : undefined;
              callbacks.current.onReceipt({ actionId: input.id, kind: input.kind, focus });
            }
            if (message.status !== "applied") callbacks.current.onNotice({ kind: message.status, code: typeof message.code === "string" ? message.code : undefined });
            if (message.status === "applied" && input.kind === "clipboard_copy" && typeof message.clipboardText === "string") {
              callbacks.current.onCopy(message.clipboardText);
            }
          } else if (connection.focusedInput && message?.type === "focus_changed" && message.focus === null && connection.focus
            && message.previousFocusId === connection.focus.value.id) {
            const id = connection.focus.value.id;
            connection.focus = undefined;
            callbacks.current.onFocusLost(id);
          }
        };
      } catch (failure) {
        if (!controller.signal.aborted) failed(failure instanceof APIError && [401, 403, 404, 410].includes(failure.status));
      }
    }

    void connect(mode);
    return () => {
      controller.abort();
      window.clearTimeout(startupTimer);
      window.clearTimeout(retryTimer);
      const connection = current.current;
      current.current = undefined;
      disconnect(connection);
    };
  }, [sessionID, runID, mode, requestFocusedInput, retry]);

  const input = useCallback((picture: StreamPicture, value: BrowserStreamInput, focusID?: string) => {
    const connection = current.current;
    if (!connection || !mode || mode !== "control" || connection.mode !== "control" || !connection.ready || connection.pending
      || !picture.header.interactive || connection.id !== picture.connectionID
      || connection.socket.readyState !== WebSocket.OPEN || picture.header.revision !== revision) return;
    const canBind = value.kind === "insert_text" || value.kind === "clipboard_paste" || value.kind === "key";
    const bound = canBind && focusID && connection.focusedInput && connection.focus?.value.id === focusID
      && connection.focus.revision === revision && connection.focus.tabID === picture.header.tabId;
    const requiresFocus = connection.focusedInput && canBind && !(value.kind === "key" && (value.key === "Tab" || value.key === "Escape"));
    if ((focusID || requiresFocus) && !bound) return;
    // Negotiated control validates the frame anchor and unique action ID on the server. A stable image may have no replacement after a click.
    if (!connection.focusedInput && picture.header.seq <= connection.consumedSequence) return;
    const actionId = newRequestID();
    const message = JSON.stringify({ type: "input", actionId, revision, frameId: picture.header.frameId, tabId: picture.header.tabId,
      ...value, ...(bound ? { focusId: focusID } : {}) });
    if (new TextEncoder().encode(message).length > 16 * 1024) {
      callbacks.current.onNotice({ kind: "rejected", code: "input_too_large" });
      return;
    }
    connection.consumedSequence = Math.max(connection.consumedSequence, picture.header.seq);
    connection.pending = { id: actionId, kind: value.kind, tabID: picture.header.tabId, revision };
    setPending(true);
    try {
      connection.socket.send(message);
    } catch {
      connection.socket.close();
    }
    connection.ackTimer = window.setTimeout(() => {
      if (current.current !== connection || connection.pending?.id !== actionId) return;
      callbacks.current.onNotice({ kind: "outcome_unknown" });
      connection.pending = undefined;
      connection.socket.close();
    }, timeout);
    return actionId;
  }, [mode, revision]);

  return { status, connectionID, pending, focusedInput, input, reconnect: () => setRetry((value) => value + 1) };
}
