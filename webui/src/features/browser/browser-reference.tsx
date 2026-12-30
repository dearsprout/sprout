import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api, observeConversationEvents } from "@/client/api";
import type { BrowserRun } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { isPhone } from "@/lib/phone";
import { Dialog, DialogContent, DialogDescription, DialogTitle, sheetContentMotion, sheetOverlayMotion } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { registerBrowserViewer } from "./browser-viewer-state";
import { BrowserRunDetails, BrowserViewerHeader } from "./run-details";

export function BrowserReference({ sessionID, id, title, close }: { sessionID: string; id: string; title: string; close: () => void }) {
  const [run, setRun] = useState<BrowserRun>();
  const [error, setError] = useState("");
  const [locked, setLocked] = useState(false);
  const [phone] = useState(isPhone);
  const request = useRef<AbortController>(null);
  const opener = useRef<HTMLElement>(null);
  const [surface, setSurface] = useState<HTMLDivElement | null>(null);

  useLayoutEffect(() => registerBrowserViewer(sessionID, id), [sessionID, id]);

  useLayoutEffect(() => {
    const viewport = window.visualViewport;
    const panel = surface;
    if (!viewport || !panel) return;
    let nextFrame = 0;
    function resize() {
      if (!viewport || !panel) return;
      const focused = document.activeElement;
      const editing = (focused instanceof HTMLInputElement || focused instanceof HTMLTextAreaElement) && !focused.readOnly && panel.contains(focused);
      if (editing && viewport.scale === 1 && window.innerHeight - viewport.height > 80) {
        panel.style.setProperty("--sprout-browser-height", `${Math.round(viewport.height)}px`);
        panel.style.setProperty("--sprout-browser-top", `${Math.max(0, Math.round(viewport.offsetTop))}px`);
      } else {
        panel.style.removeProperty("--sprout-browser-height");
        panel.style.removeProperty("--sprout-browser-top");
      }
    }
    function scheduleResize() {
      cancelAnimationFrame(nextFrame);
      nextFrame = requestAnimationFrame(resize);
    }
    viewport.addEventListener("resize", scheduleResize);
    viewport.addEventListener("scroll", scheduleResize);
    panel.addEventListener("focusin", scheduleResize);
    panel.addEventListener("focusout", scheduleResize);
    resize();
    return () => {
      cancelAnimationFrame(nextFrame);
      viewport.removeEventListener("resize", scheduleResize);
      viewport.removeEventListener("scroll", scheduleResize);
      panel.removeEventListener("focusin", scheduleResize);
      panel.removeEventListener("focusout", scheduleResize);
    };
  }, [surface]);

  const update = useCallback((next: BrowserRun, allowSameRevision = true) => {
    if (next.id !== id || next.sessionId !== sessionID) return;
    setRun((current) => !current || next.revision > current.revision || (allowSameRevision && next.revision === current.revision) ? next : current);
  }, [id, sessionID]);

  const refresh = useCallback(async () => {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    try {
      const next = await api.browserRun(sessionID, id, controller.signal);
      if (!controller.signal.aborted) {
        if (next.id !== id || next.sessionId !== sessionID) {
          setError("此会话中的浏览器窗口已不可用。");
        } else {
          update(next);
          setError("");
        }
      }
    } catch (failure) {
      if (!controller.signal.aborted) setError(errorMessage(failure));
    } finally {
      if (request.current === controller) request.current = null;
    }
  }, [id, sessionID, update]);

  useEffect(() => {
    void refresh();
    const stop = observeConversationEvents(sessionID, (event) => {
      if (event.type === "browser.updated" && event.data && typeof event.data === "object" && "runId" in event.data && event.data.runId === id) void refresh();
    }, (connected) => { if (connected) void refresh(); });
    window.addEventListener("online", refresh);
    return () => {
      stop();
      request.current?.abort();
      request.current = null;
      window.removeEventListener("online", refresh);
    };
  }, [id, refresh, sessionID]);

  const active = run && ["starting", "ready", "running", "waiting_for_user"].includes(run.status);
  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") void refresh();
    }, 1_500);
    return () => window.clearInterval(timer);
  }, [active, refresh]);

  return <Dialog open onOpenChange={(open) => { if (!open && !locked) close(); }}>
    <DialogContent motion={false} ref={setSurface} showCloseButton={false} data-theme="dark"
      overlayProps={phone ? { className: sheetOverlayMotion } : undefined}
      className={cn("top-[var(--sprout-browser-top,0px)] left-0 flex h-[var(--sprout-browser-height,100dvh)] w-full max-w-none translate-x-0 translate-y-0 flex-col gap-0 overflow-hidden rounded-none border-0 bg-[#070708] p-0 text-stone-100 ring-0 dark:bg-[#070708]", phone && sheetContentMotion)}
      onOpenAutoFocus={() => { opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null; }}
      onCloseAutoFocus={(event) => {
        if (!opener.current?.isConnected) return;
        event.preventDefault();
        opener.current.focus({ preventScroll: true });
      }}>
      <DialogTitle className="sr-only">{run?.title || title || "浏览器任务"}</DialogTitle>
      <DialogDescription className="sr-only">浏览器窗口</DialogDescription>
      {run ? <BrowserRunDetails key={run.id} run={run} task={title} loadError={error} update={update} refresh={refresh} close={close} onPendingChange={setLocked} /> : <>
        <BrowserViewerHeader title={error ? "浏览器" : "正在打开浏览器画面…"} close={close} cloud />
        <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-4">
          {error ? <><Failure message={error} /><Button type="button" onClick={() => void refresh()}>重新读取窗口</Button></> : <Loading />}
        </div>
      </>}
    </DialogContent>
  </Dialog>;
}
