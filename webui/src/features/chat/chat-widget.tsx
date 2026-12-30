import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api } from "@/client/api";
import type { CardOf, ChatWidget } from "@/client/api";
import { useBrowserDark } from "@/lib/browser-theme";
import { assistantBubbleColor } from "./bubble";
import { cardInSight, chatScrolling, keepWidget, keepWidgetState, keptWidget, rememberedHeight, rememberHeight, stateRequest, stateWriter, takeFrames, watchChatScrolling, widgetHeight } from "./widget";
import { cn } from "@/lib/utils";

/** Room for a card never measured on this device; virtual-window.ts counts with the same. */
const unknownHeight = 240;

/** Measures the cards further away one at a time while the chat is at rest, newest first, so each has its room before it is reached. */
export function WidgetHeights({ sessionID, cards, mobile, onReserved }: {
  sessionID: string; cards: CardOf<"widget">[]; mobile: boolean; onReserved: () => void;
}) {
  const [card, setCard] = useState<CardOf<"widget">>();
  const tried = useRef(new Set<string>());
  useEffect(() => {
    if (card) return;
    let timer = 0;
    const next = () => {
      if (chatScrolling() || document.hidden) {
        timer = window.setTimeout(next, 1000);
        return;
      }
      const missing = cards.slice(0, 24).find(({ id }) => !tried.current.has(id) && !rememberedHeight(id, mobile));
      if (!missing) return;
      tried.current.add(missing.id);
      setCard(missing);
    };
    timer = window.setTimeout(next, 600);
    return () => window.clearTimeout(timer);
  }, [card, cards, mobile]);
  return card && <WidgetCard key={card.id} sessionID={sessionID} reference={card} mobile={mobile} radius="0" menuOpen={false}
    onSettled={() => { setCard(undefined); onReserved(); }} />;
}

/**
 * A page inside the reply. The outer element keeps the row's room; the one inside it is what the menu lifts.
 * `onHold` runs when a finger rests on the card: touches in the frame never reach the chat, so the shell reports it.
 */
export function WidgetCard({ sessionID, reference, mobile, radius, menuOpen, onHold, onSettled }: {
  radius: string; sessionID: string; reference: CardOf<"widget">; mobile: boolean; menuOpen: boolean; onHold?: (card: HTMLElement) => void;
  /** The card has its height, or never will. */
  onSettled?: () => void;
}) {
  const frame = useRef<HTMLIFrameElement>(null);
  const lift = useRef<HTMLDivElement>(null);
  const hold = useRef(onHold);
  const settled = useRef(onSettled);
  useEffect(() => { hold.current = onHold; settled.current = onSettled; });
  const bridge = useRef<MessagePort | undefined>(undefined);
  const dark = useBrowserDark();
  const theme = useMemo(() => ({
    theme: dark ? "dark" : "light",
    variables: {
      "--sprout-widget-bubble": assistantBubbleColor(mobile, dark),
      "--sprout-widget-font-size": mobile ? "1.0625rem" : "1rem",
    },
  }), [dark, mobile]);
  const currentTheme = useRef(theme);
  const [height, setHeight] = useState(() => rememberedHeight(reference.id, mobile) ?? unknownHeight);
  const [returning] = useState(() => Boolean(keptWidget(reference.id)));
  const phone = useRef(mobile);
  useEffect(() => { phone.current = mobile; });
  const [status, setStatus] = useState<"loading" | "ready" | "failed">("loading");
  const { id, title, summary } = reference;
  const fallback = summary || title;

  useLayoutEffect(() => {
    currentTheme.current = theme;
    bridge.current?.postMessage({ type: "html-preview-theme", ...theme });
  }, [theme]);

  useLayoutEffect(() => {
    const element = frame.current;
    if (!element) return;
    const controller = new AbortController();
    const { signal } = controller;
    let widget: ChatWidget | undefined;
    let port: MessagePort | undefined;
    let write: ReturnType<typeof stateWriter> | undefined;
    let loaded = false;
    let visible = true;
    let wantsFrames = false;
    let stopFrames: (() => void) | undefined;
    const runFrames = () => {
      if (visible && wantsFrames && !signal.aborted) stopFrames ??= takeFrames(() => port?.postMessage({ type: "html-widget-frame" }));
      else {
        stopFrames?.();
        stopFrames = undefined;
      }
    };

    function close() {
      controller.abort();
      window.clearTimeout(timer);
      stopFrames?.();
      port?.close();
      bridge.current = undefined;
    }
    function fail() {
      if (!signal.aborted) {
        close();
        setStatus("failed");
        settled.current?.();
      }
    }
    const timer = window.setTimeout(fail, 15000);

    function connect() {
      if (signal.aborted || !port || !widget || write) return;
      const { html, state, stateVersion } = widget;
      write = stateWriter(stateVersion, {
        signal,
        save: async next => {
          const saved = await api.saveWidgetState(sessionID, id, next, signal);
          keepWidgetState(id, saved);
          return saved;
        },
        read: () => api.widgetState(sessionID, id, signal),
        apply: confirmed => {
          keepWidgetState(id, confirmed);
          if (!signal.aborted) port?.postMessage({ type: "html-widget-state", ...confirmed });
        },
        failed: fail,
      });
      port.onmessage = ({ data }) => {
        if (signal.aborted) return;
        switch (data?.type) {
          case "html-preview-render-error":
            fail();
            break;
          case "html-preview-resize":
          case "html-preview-render-complete": {
            const height = widgetHeight(data.height);
            if (!height) return;
            setHeight(height);
            rememberHeight(id, phone.current, height);
            if (data.type === "html-preview-render-complete") {
              window.clearTimeout(timer);
              setStatus("ready");
              settled.current?.();
            }
            break;
          }
          case "html-widget-frames":
            wantsFrames = data.wanted === true;
            runFrames();
            break;
          case "html-widget-press":
            if (lift.current) hold.current?.(lift.current);
            break;
          case "chat-widget-state": {
            const state = stateRequest(data);
            if (state) void write?.(state);
          }
        }
      };
      bridge.current = port;
      port.postMessage({ type: "html-preview-content", html, ...currentTheme.current, widgetState: state, widgetStateVersion: stateVersion });
      if (!visible) port.postMessage({ type: "html-widget-visibility", visible });
      if (chatScrolling()) port.postMessage({ type: "html-widget-scrolling", scrolling: true });
    }
    const unwatch = watchChatScrolling(scrolling => {
      if (write) port?.postMessage({ type: "html-widget-scrolling", scrolling });
    });
    signal.addEventListener("abort", unwatch);

    // Rows are mounted well before they are seen. A page out of sight stands still.
    const sight = new IntersectionObserver(entries => {
      const last = entries.at(-1);
      const seen = !last || cardInSight(last);
      if (seen === visible) return;
      visible = seen;
      if (write) port?.postMessage({ type: "html-widget-visibility", visible });
      runFrames();
    }, { threshold: Array.from({ length: 21 }, (_, step) => step / 20) });
    sight.observe(element);
    signal.addEventListener("abort", () => sight.disconnect());

    window.addEventListener("message", event => {
      if (port || event.source !== element.contentWindow || event.origin !== "null"
          || event.data?.type !== "html-preview-shell-ready" || !event.ports[0]) return;
      port = event.ports[0];
      connect();
    }, { signal });
    element.addEventListener("load", () => {
      if (loaded) fail();
      loaded = true;
    }, { signal });
    // Install the ready listener before navigation, including on a fast local connection.
    if (!element.hasAttribute("src")) element.src = api.widgetShellURL;
    const known = keptWidget(id);
    if (known?.sessionId === sessionID) {
      widget = known;
      connect();
      // Only the state can have moved on. A local edit made meanwhile has a newer version.
      void api.widgetState(sessionID, id, signal).then(latest => {
        if (signal.aborted || latest.stateVersion <= (keptWidget(id)?.stateVersion ?? 0)) return;
        keepWidgetState(id, latest);
        if (write) write.confirmed(latest);
        else widget = { ...known, ...latest };
      }).catch(() => undefined);
    } else void api.widget(sessionID, id, signal).then(value => {
      if (value.id !== id || value.sessionId !== sessionID || value.kind !== "html") return fail();
      keepWidget(value);
      widget = value;
      connect();
    }).catch(fail);
    return close;
  }, [sessionID, id]);

  return (
    <div data-card="" className="w-[540px] max-w-full min-w-0">
      <div ref={lift} data-message-menu-open={menuOpen ? "" : undefined}
        className="motion-safe:transition-transform motion-safe:duration-200">
        <div className="relative w-full overflow-hidden" aria-busy={status === "loading"}
          style={{ backgroundColor: theme.variables["--sprout-widget-bubble"], borderRadius: radius }}>
          {status === "loading" && !returning && <span className="absolute inset-0 flex items-center truncate px-[15px] text-sm text-[#505357] dark:text-[#c9c9cc]">{fallback}</span>}
          {status === "failed" ? <p role="status" className="px-[15px] py-[11px] text-sm wrap-anywhere">{fallback}</p>
            : <iframe ref={frame} title={title || fallback} sandbox="allow-scripts" referrerPolicy="no-referrer"
              className={cn("block w-full border-0 motion-safe:transition-opacity motion-safe:duration-150", status !== "ready" && "opacity-0",
                (status !== "ready" || menuOpen) && "pointer-events-none")}
              style={{ height, colorScheme: theme.theme }} />}
        </div>
      </div>
    </div>
  );
}
