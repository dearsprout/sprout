import { useAppAccent } from "@/features/apps/app-accent";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, observeConversationEvents } from "@/client/api";
import { Button } from "@/components/ui/button";
import { glassSurface } from "@/components/ui/glass";
import { useBrowserDark } from "@/lib/browser-theme";
import { cn } from "@/lib/utils";
import {
  callDynamicApp, dynamicPublicationChanged, isDynamicQueryList, isDynamicRecord, isDynamicRequestID, isDynamicRevision,
  isDynamicVersion, readDynamicDocument, readDynamicRequest, readDynamicApp, readDynamicTask,
} from "./dynamic-app-api";
import type { DynamicPublication, DynamicReceipt, DynamicTaskStatus } from "./dynamic-app-api";
import { dynamicFrame } from "./dynamic-app-frame";
import type { DynamicFrame, DynamicInsets } from "./dynamic-app-frame";
import { AppPending, useAppInsets, useAppReveal } from "./app-frame-shell";
import { term } from "@/lib/skin-theme";

const unavailable = () => `暂时无法读取动态${term.app}，请重试。`;
/** Notices float over the page under the top bar, as iOS shows them (a glass capsule). */
const floatingNotice = cn(glassSurface, "pointer-events-auto relative z-10 flex max-w-full flex-wrap items-center justify-center gap-x-3 gap-y-1 rounded-[22px] px-4 py-2.5 text-[13px]");
const viewTimeout = 12_000;
const callTimeout = 14_000;
/** An action may search, ask a model or draw a picture; the service ends it after 180 seconds. */
const actionTimeout = 200_000;

type Theme = "light" | "dark";
type AppView = { publication: DynamicPublication; frame: DynamicFrame };
type HostMessage =
  | ({ type: "result"; id: string } & DynamicReceipt)
  | { type: "result"; id: string; task: DynamicTaskStatus }
  | { type: "error"; id: string; code: string }
  | { type: "invalidated"; revision: number; queries: string[] }
  | { type: "theme"; theme: Theme }
  | { type: "resync" }
  | { type: "publication_changed" };

export function DynamicApp({ initial }: { initial: DynamicPublication }) {
  const [view, setView] = useState<AppView>();
  const [reading, setReading] = useState(true);
  const [failure, setFailure] = useState("");
  const [newVersion, setNewVersion] = useState(false);
  const request = useRef<AbortController>(undefined);
  const activeFrame = useRef<string>(undefined);
  const insets = useAppInsets();
  const color = useAppAccent();
  const accent = useRef(color);
  accent.current = color;
  const changed = useCallback((nonce: string, outdated: boolean) => {
    if (activeFrame.current === nonce) setNewVersion(outdated);
  }, []);
  const appID = initial.appId;

  const load = useCallback(async (publication?: DynamicPublication, previousVersion?: string) => {
    if (request.current) return;
    const controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(viewTimeout)]);
    request.current = controller;
    setReading(true);
    setFailure("");
    try {
      const next = publication ?? await readDynamicApp(appID, signal);
      signal.throwIfAborted();
      if (next.version === previousVersion) {
        setFailure("暂时无法读取新版，请稍后重试。");
        return;
      }
      const source = await readDynamicDocument(next, signal);
      const frame = await dynamicFrame(source, insets.latest.current, accent.current);
      signal.throwIfAborted();
      activeFrame.current = frame.pageNonce;
      setView({ publication: next, frame });
      if (!publication) setNewVersion(false);
    } catch (error) {
      if (controller.signal.aborted) return;
      if (dynamicPublicationChanged(error)) setNewVersion(true);
      else setFailure(error instanceof APIError && error.status === 404 ? `这个${term.app}的发布件已不可用。` : unavailable());
    } finally {
      if (request.current === controller) {
        request.current = undefined;
        setReading(false);
      }
    }
  }, [appID, insets.latest]);

  useEffect(() => {
    void load(initial);
    return () => {
      request.current?.abort();
      request.current = undefined;
      activeFrame.current = undefined;
    };
  }, [initial, load]);

  const content = <>
    {newVersion && <div className={floatingNotice}>
      <p role="status" className="text-center text-stone-600 dark:text-[#adadad]">{view ? `${term.app}有新版。当前草稿仍在此页，打开新版会重新载入页面。` : `${term.app}有可用的新版本。`}</p>
      <button type="button" className="font-semibold disabled:opacity-50" disabled={reading} onClick={() => void load(undefined, view?.publication.version)}>打开新版</button>
    </div>}
    {reading && (view ? <div className="relative z-10 flex justify-center">
      <Loading inline label={newVersion ? "正在读取新版" : `正在读取动态${term.app}`} />
    </div> : <AppPending />)}
    {failure && <div className="pointer-events-auto relative z-10 flex flex-col items-center gap-2">
      <Failure message={failure} />
      {!newVersion && <Button type="button" variant="glass" size="sm" onClick={() => void load()}>重试读取{term.app}</Button>}
    </div>}
    {view && <AppFrame key={view.frame.pageNonce} view={view} changed={changed} insets={insets.value}
      retry={() => void load(view.publication)} />}
  </>;

  // iOS AppScreen: the page fills the space from the very top, under the floating bar; notices float over it.
  return <div className="relative min-h-0 flex-1">
    <div className="pointer-events-none absolute inset-0 flex flex-col items-center gap-2.5 px-5 pt-[calc(var(--sprout-app-top,0px)+8px)]">
      {insets.probes}
      {content}
    </div>
  </div>;
}

function AppFrame({ view, changed, insets, retry }: {
  view: AppView; changed: (nonce: string, outdated: boolean) => void; insets: DynamicInsets; retry: () => void;
}) {
  const iframe = useRef<HTMLIFrameElement>(null);
  const insetsNow = useRef(insets);
  insetsNow.current = insets;
  const transport = useRef<MessagePort>(undefined);
  const stop = useRef<() => void>(undefined);
  const loadedOnce = useRef(false);
  const [ready, setReady] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const revealed = useAppReveal(iframe, view.publication.appId, ready && loaded);
  const [failure, setFailure] = useState("");
  const [disconnected, setDisconnected] = useState(false);
  const dark = useBrowserDark();
  const accent = useAppAccent();

  useLayoutEffect(() => {
    const target = iframe.current?.contentWindow;
    if (!target) return;
    const { publication, frame } = view;
    const controller = new AbortController();
    const pending = new Set<string>();
    let port: MessagePort | undefined;
    let outdated = false;
    let eventRevision = publication.revision;
    let latestRevision = publication.revision;
    let versionRevision = publication.revision;
    let syncing = false;

    function send(message: HostMessage) {
      port?.postMessage(message);
    }

    function updateVersion(version: string, revision: number) {
      if (revision < versionRevision) return;
      versionRevision = revision;
      latestRevision = Math.max(latestRevision, revision);
      const next = version !== publication.version;
      if (next === outdated) return;
      outdated = next;
      changed(frame.pageNonce, next);
      send({ type: next ? "publication_changed" : "resync" });
    }

    const unsubscribe = observeConversationEvents(publication.appId, (event) => {
      if (event.type !== "app.updated" || !isDynamicRecord(event.data)) return;
      const change = event.data;
      if (change.appId !== publication.appId || !isDynamicVersion(change.version) ||
          !isDynamicRevision(change.revision) || change.revision <= eventRevision ||
          !isDynamicQueryList(change.invalidatedQueries)) return;
      eventRevision = change.revision;
      updateVersion(change.version, eventRevision);
      if (!outdated && change.version === publication.version) {
        send({ type: "invalidated", revision: eventRevision, queries: change.invalidatedQueries });
      }
    }, (connected) => {
      setDisconnected(!connected);
      if (connected) void resync();
    });

    async function resync() {
      if (!port || syncing || controller.signal.aborted) return;
      syncing = true;
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(viewTimeout)]);
      try {
        const current = await readDynamicApp(publication.appId, signal);
        if (!controller.signal.aborted) updateVersion(current.version, current.revision);
      } catch {
        // Loaded queries may recover even if the publication check times out.
      } finally {
        syncing = false;
        if (!outdated && !controller.signal.aborted) send({ type: "resync" });
      }
    }

    function onVisible() {
      if (document.visibilityState === "visible") void resync();
    }

    function onOffline() { setDisconnected(true); }

    const timer = window.setTimeout(() => {
      if (port && loadedOnce.current) return;
      closePort();
      setFailure(unavailable());
    }, viewTimeout);

    function closePort() {
      if (controller.signal.aborted) return;
      controller.abort();
      window.clearTimeout(timer);
      window.removeEventListener("message", connect);
      window.removeEventListener("online", onVisible);
      window.removeEventListener("offline", onOffline);
      document.removeEventListener("visibilitychange", onVisible);
      unsubscribe();
      if (transport.current === port) transport.current = undefined;
      port?.close();
      port = undefined;
    }

    stop.current = closePort;

    async function receive(event: MessageEvent<unknown>) {
      if (controller.signal.aborted) return;
      const { data } = event;
      if (!isDynamicRecord(data) || !isDynamicRequestID(data.id) || pending.has(data.id)) return;
      const request = readDynamicRequest(data);
      if (!request || pending.size >= 16 || (outdated && request.kind === "query")) {
        const code = !request ? "invalid_request" : outdated && request.kind === "query" ? "publication_changed" : "too_many_requests";
        send({ type: "error", id: data.id, code });
        return;
      }
      pending.add(request.id);
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(request.kind === "action" ? actionTimeout : callTimeout)]);
      try {
        if (request.kind === "task") {
          const task = await readDynamicTask(publication, request.taskId, signal);
          if (!controller.signal.aborted) send({ type: "result", id: request.id, task });
          return;
        }
        let reply = await callDynamicApp(publication, request, signal);
        if (controller.signal.aborted) return;
        if (request.kind === "query") {
          if (!outdated && reply.revision < latestRevision) reply = await callDynamicApp(publication, request, signal);
          if (controller.signal.aborted) return;
          if (outdated || reply.revision < latestRevision) {
            send({ type: "error", id: request.id, code: outdated ? "publication_changed" : "app_state_changed" });
            return;
          }
        }
        latestRevision = Math.max(latestRevision, reply.revision);
        send({ type: "result", id: request.id, ...reply });
      } catch (error) {
        if (controller.signal.aborted) return;
        if (dynamicPublicationChanged(error) && !outdated) updateVersion("", latestRevision + 1);
        const code = signal.aborted ? "request_timeout" : error instanceof APIError ? (error.code ?? error.message) : "";
        send({ type: "error", id: request.id, code: /^[a-z][a-z0-9_]{0,63}$/.test(code) ? code : "request_failed" });
      } finally {
        pending.delete(request.id);
      }
    }

    function connect(event: MessageEvent<unknown>) {
      if (controller.signal.aborted || event.source !== target || event.origin !== window.origin ||
          !isDynamicRecord(event.data) || event.data.pageNonce !== frame.pageNonce) return;
      if (event.data.type === "sprout.app.frame_left") {
        closePort();
        setFailure(`${term.app}页面已离开，请重试读取。`);
        return;
      }
      if (port || event.data.type !== "sprout.app.ready") return;
      const channel = new MessageChannel();
      channel.port1.onmessage = (event: MessageEvent<unknown>) => { void receive(event); };
      port = channel.port1;
      transport.current = port;
      const theme: Theme = document.documentElement.dataset.theme === "dark" ? "dark" : "light";
      target?.postMessage({ type: "sprout.app.connect", pageNonce: frame.pageNonce, theme }, window.origin, [channel.port2]);
      target?.postMessage({ type: "sprout.app.insets", pageNonce: frame.pageNonce, ...insetsNow.current }, window.origin);
      if (outdated) send({ type: "publication_changed" });
      void resync();
      setReady(true);
    }

    window.addEventListener("message", connect);
    window.addEventListener("online", onVisible);
    window.addEventListener("offline", onOffline);
    document.addEventListener("visibilitychange", onVisible);
    return () => { closePort(); stop.current = undefined; };
  }, [view, changed]);

  useEffect(() => {
    transport.current?.postMessage({ type: "theme", theme: dark ? "dark" : "light" } satisfies HostMessage);
    if (ready) iframe.current?.contentWindow?.postMessage({
      type: "sprout.app.theme", pageNonce: view.frame.pageNonce, theme: dark ? "dark" : "light", accent,
    }, window.origin);
  }, [dark, ready, accent, view.frame.pageNonce]);

  const insetTop = insets.top;
  const insetBottom = insets.bottom;
  useEffect(() => {
    if (!transport.current) return;
    iframe.current?.contentWindow?.postMessage({ type: "sprout.app.insets", pageNonce: view.frame.pageNonce, top: insetTop, bottom: insetBottom }, window.origin);
  }, [insetTop, insetBottom, view.frame.pageNonce]);

  function loadedFrame() {
    if (!loadedOnce.current) {
      loadedOnce.current = true;
      setLoaded(true);
      return;
    }
    stop.current?.();
    setFailure(`${term.app}页面已离开，请重试读取。`);
  }

  if (failure) return <div className="pointer-events-auto relative z-10 flex flex-col items-center gap-2">
    <Failure message={failure} />
    <Button type="button" variant="glass" size="sm" onClick={retry}>重试读取{term.app}</Button>
  </div>;

  return <>
    {disconnected && <p role="status" className={cn(floatingNotice, "text-stone-600 dark:text-[#adadad]")}>
      实时连接已断开。重连后将更新当前页面。
    </p>}
    <div aria-busy={!revealed} className="pointer-events-auto absolute inset-0 min-w-0">
      {!revealed && <AppPending />}
      <iframe ref={iframe} title={`动态${term.app}页面`} referrerPolicy="no-referrer" srcDoc={view.frame.html}
        className={cn("absolute inset-0 block size-full border-0 transition-opacity duration-200", !revealed && "opacity-0")}
        onLoad={loadedFrame}
        onError={() => { stop.current?.(); setFailure(unavailable()); }} />
    </div>
  </>;
}
