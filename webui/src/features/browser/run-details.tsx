import { LoaderCircle } from "lucide-react";
import { ArrowLeft, ArrowRight, Check, ChevronLeft, ChevronRight, Clipboard, Command, Compass, FileSearch, Globe, Hand, Keyboard, LogOut, MousePointer2, RotateCw } from "@/components/ui/icons";
import { DropdownMenu } from "radix-ui";
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import type { FormEvent, PointerEvent, ReactNode, RefObject } from "react";
import { flushSync } from "react-dom";
import { Failure } from "@/components/ui/feedback";
import { APIError, api, browserReasonText, newRequestID } from "@/client/api";
import type { BrowserActionInput, BrowserFrameInput, BrowserPage, BrowserRun, BrowserStreamInput, BrowserStreamKey, BrowserStreamMode } from "@/client/api";
import { errorMessage } from "@/client/format";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { isPhone } from "@/lib/phone";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { pressMenuPanel, pressMenuRow } from "@/components/ui/press-menu";
import { AssistantPortrait } from "@/features/identity/portrait";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { useCanvasCover } from "@/lib/canvas";
import { cn } from "@/lib/utils";
import { PageInfoSheet } from "./page-info-sheet";
import { contentPoint, editableAt } from "./browser-stream";
import { browserEnded, browserStatuses, browserStatusLabel } from "./browser-status";
import type { StreamPicture } from "./browser-stream";
import { mayHideViewerControls } from "./viewer-controls";
import { useRemoteKeyboard } from "./remote-keyboard";
import { useBrowserStream } from "./use-browser-stream";

function previewRevoked(failure: unknown) {
  return failure instanceof APIError && ([401, 403, 404, 410].includes(failure.status)
    || failure.status === 409 && failure.code === "unavailable");
}

const conflictLabels: Record<string, string> = {
  busy: "浏览器正在处理其他操作。",
  wrong_controller: "浏览器控制权已变化。",
  revision_conflict: "浏览器状态已变化。",
  stale_reference: "页面元素已变化。请重新观察页面。",
  unavailable: "浏览器窗口已不可用。",
  history_unavailable: "这个方向没有浏览记录。",
  outcome_unknown: "操作可能已经执行。请观察页面确认结果。",
  return_failed: "页面重新加载失败，你仍控制浏览器。可以继续操作或再次交还。",
  input_too_large: "输入内容过长，请分段发送。",
  stale_focus: "网页输入框已失焦，请重新点按。",
};

const historyControls = [
  { kind: "back", icon: ArrowLeft, label: "后退" },
  { kind: "forward", icon: ArrowRight, label: "前进" },
] as const;

function browserError(failure: unknown) {
  if (failure instanceof APIError) {
    if (failure.status === 409) return conflictLabels[failure.code ?? ""] ?? "浏览器状态已变化。";
    if (failure.status === 403) return "服务拒绝了此网页操作。";
    if (failure.status === 404) return "此会话中的浏览器窗口已不可用。";
  }
  return errorMessage(failure);
}

export function shareableLocation(value: string | undefined) {
  if (!value) return undefined;
  try {
    const url = new URL(value);
    if (!["http:", "https:"].includes(url.protocol) || !url.hostname || url.username || url.password) return undefined;
    url.search = "";
    url.hash = "";
    return url;
  } catch {
    return undefined;
  }
}

export function BrowserViewerHeader({ title, subtitle, close, locked = false, cloud = false, trailing }: {
  title: string;
  subtitle?: string;
  close: () => void;
  locked?: boolean;
  cloud?: boolean;
  trailing?: ReactNode;
}) {
  return <div className={cloud
    ? "grid grid-cols-[88px_minmax(0,1fr)_88px] items-center gap-1 px-4 pt-[var(--bar-inset)] pb-2.5"
    : "grid grid-cols-[44px_minmax(0,1fr)_minmax(44px,auto)] items-center gap-3 px-3 pt-[max(8px,env(safe-area-inset-top))] pb-2 sm:px-5"}>
    <Button type="button" size="icon-lg" variant="ghost" aria-label="关闭查看" disabled={locked} onClick={close}
      className={cloud ? "rounded-full border-white/10 bg-[#28282a] text-white hover:bg-[#38383a] hover:text-white" : "rounded-xl bg-white/8 text-white hover:bg-white/16 hover:text-white"}>
      <Glyph name="close" size={18} />
    </Button>
    <div className={cloud ? "min-w-0 text-center" : "min-w-0 text-center sm:text-start"} role="status">
      <div className="truncate text-base font-semibold text-white">{title}</div>
      {subtitle && <div className="truncate text-xs text-stone-300">{subtitle}</div>}
    </div>
    {trailing}
  </div>;
}

export function BrowserRunDetails({ run, task, loadError, update, refresh, close, onPendingChange }: {
  run: BrowserRun;
  /** The task as the chat card names it. */
  task: string;
  loadError: string;
  update: (run: BrowserRun, allowSameRevision?: boolean) => void;
  refresh: () => Promise<void>;
  close: () => void;
  onPendingChange: (pending: boolean) => void;
}) {
  const { id, sessionId, revision } = run;
  const reported = useRef<{ width: number; height: number }>(undefined);
  const fresh = !loadError;
  const reviewKey = `sprout.browser-review.${sessionId}/${id}`;
  const [review, setReviewPhase] = useState<"refresh" | "observe" | undefined>(() => {
    try {
      return window.sessionStorage.getItem(reviewKey) ? "refresh" : undefined;
    } catch {
      return undefined;
    }
  });
  const [observation, setObservation] = useState<{ revision: number; page: BrowserPage }>();
  const [error, setError] = useState("");
  const [pendingAction, setPendingAction] = useState<BrowserActionInput["kind"] | "refresh" | "stop">();
  const [previewProgress, setPreviewProgress] = useState<{ key: string; busy: boolean }>();
  const [previewSequence, setPreviewSequence] = useState(0);
  const [previewReset, setPreviewReset] = useState(0);
  const [viewerID] = useState(newRequestID);
  const [url, setURL] = useState<string>();
  const [addressFocused, setAddressFocused] = useState(false);
  const [ref, setRef] = useState("");
  const [text, setText] = useState("");
  const [shareStatus, setShareStatus] = useState("");
  const [shareField, setShareField] = useState(false);
  const [confirm, setConfirm] = useState<"stop" | "close">();
  const [phone] = useState(isPhone);
  const [pageInfo, setPageInfo] = useState(false);
  const [advertisedControl, setAdvertisedControl] = useState(false);
  const [advertisedFocus, setAdvertisedFocus] = useState(false);
  const [navigationOpen, setNavigationOpen] = useState(false);
  const [controlsHidden, setControlsHidden] = useState(false);
  const [controlActivity, setControlActivity] = useState(0);
  const [previewReady, setPreviewReady] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const [auxiliaryOpen, setAuxiliaryOpen] = useState(false);
  const [background, setBackground] = useState(document.visibilityState !== "visible");
  const viewer = useRef<HTMLDivElement>(null);
  const keyboardNavigation = useRef(false);
  const [keysShown, setKeysShown] = useState(false);
  const [pageKeys, setPageKeys] = useState<PageKeys>();
  const scope = useRef<AbortController | null>(null);
  const acting = useRef(false);
  const previewing = useRef(false);
  const formID = useId();

  function setReview(phase?: "refresh" | "observe") {
    setReviewPhase(phase);
    try {
      if (phase) window.sessionStorage.setItem(reviewKey, "true");
      else window.sessionStorage.removeItem(reviewKey);
    } catch {
      // Keep the in-memory guard when storage is unavailable.
    }
  }

  useEffect(() => {
    const controller = new AbortController();
    scope.current = controller;
    return () => controller.abort();
  }, [id, sessionId]);

  function allowed(kind: BrowserActionInput["kind"]) {
    if (review && kind !== "close" && kind !== "stop_task" && (review !== "observe" || kind !== "observe")) return false;
    return fresh && (run.status !== "running" || kind === "takeover" || kind === "stop_task") && run.allowedActions.includes(kind);
  }

  const page = run.controller === "user" && observation?.revision === revision ? observation.page : undefined;
  const elements = page?.elements ?? [];
  const target = elements.find((element) => element.ref === ref);
  const editable = target?.role === "textbox";
  const onDevice = run.runtime === "device";
  const ended = browserEnded(run.status);
  const cloud = run.runtime === "cloud";
  // The status bar strip takes the header's colour.
  useCanvasCover(cloud ? "#070708" : "#182322");
  const canPreview = fresh && !onDevice && run.status !== "running" && run.allowedActions.includes("preview");
  const keepPreview = fresh && !onDevice && (canPreview || run.status === "running");
  const pending = pendingAction !== undefined;
  const previewKey = `${revision}:${run.status}:${run.controller}:${previewSequence}:${previewReset}`;
  const busy = pending || (canPreview && (previewProgress?.key !== previewKey || previewProgress.busy));
  const location = shareableLocation(run.url);
  const address = url ?? location?.host ?? "";
  const ownsWindow = !onDevice && run.controller === "user";
  const browserLocation = onDevice ? "设备端浏览器" : cloud ? "云端浏览器" : "服务端浏览器";
  const wantedMode = ownsWindow ? "control" : "observe";
  const hasControl = ownsWindow && fresh && Boolean(run.streamModes?.includes("control"));
  useLayoutEffect(() => {
    if (!fresh || !ownsWindow || run.status !== "running") {
      setAdvertisedControl(hasControl);
      setAdvertisedFocus(hasControl && run.focusedInput === true);
    }
  }, [hasControl, fresh, ownsWindow, run.status, run.focusedInput]);
  const activeControlIsBusy = ownsWindow && advertisedControl && run.status === "running";
  const requestFocusedInput = run.focusedInput === true || activeControlIsBusy && advertisedFocus;
  const streamMode = fresh && !onDevice && (run.streamModes?.includes(wantedMode) || activeControlIsBusy)
    && (keepPreview || run.status === "ready" || run.status === "waiting_for_user") ? wantedMode : undefined;
  // The window reports its task's state and whether it may be stopped; stopping goes through its scoped stop_task.
  const canStopWork = Boolean(run.workId && allowed("stop_task"));
  const workCompleted = run.workStatus === "completed";
  const heading = pendingAction === "takeover" ? "正在获取控制权…" : pendingAction === "return" ? "正在交还助理…" :
    pendingAction === "stop_task" ? "正在停止任务…" :
    ownsWindow ? "全由你掌控" : ended && cloud ? "浏览器" : browserLocation;
  const status = run.availability === "offline" ? "设备离线" : browserStatusLabel(run);
  const subtitle = cloud && ended ? [status, task || run.title].filter(Boolean).join(" · ") : cloud ? [!ownsWindow && workCompleted && "已完成", location?.hostname].filter(Boolean).join(" · ") || (ownsWindow ? undefined : status) : [ownsWindow ? browserLocation : status, location?.hostname].filter(Boolean).join(" · ");

  const canHideControls = mayHideViewerControls({ cloud, controller: run.controller, status: run.status,
    previewReady, pending, failed: Boolean(loadError || error || review || run.reason),
    panelOpen: Boolean(confirm) || pageInfo || shareField || menuOpen || auxiliaryOpen || navigationOpen, background });
  const hidden = controlsHidden && canHideControls;
  function revealControls() { setControlsHidden(false); setControlActivity((value) => value + 1); }
  useEffect(() => {
    const visibility = () => { setBackground(document.visibilityState !== "visible"); setControlsHidden(false); };
    document.addEventListener("visibilitychange", visibility);
    return () => document.removeEventListener("visibilitychange", visibility);
  }, []);
  useEffect(() => {
    setControlsHidden(false);
    if (!canHideControls) return;
    const timer = window.setTimeout(() => {
      // A keyboard or screen-reader user retains the currently focused controls.
      if (keyboardNavigation.current && viewer.current?.querySelector("[data-viewer-controls]:focus-within")) return;
      setControlsHidden(true);
    }, 4500);
    return () => window.clearTimeout(timer);
  }, [canHideControls, controlActivity, id, sessionId]);

  function receiveStreamNotice(notice: { kind: "rejected" | "outcome_unknown"; code?: string }) {
    if (notice.kind === "outcome_unknown") setReview("refresh");
    setError(notice.kind === "outcome_unknown" ? conflictLabels.outcome_unknown : conflictLabels[notice.code ?? ""] ?? "服务拒绝了此浏览器操作。");
    void refresh();
  }

  function finishAction() {
    acting.current = false;
    setPendingAction(undefined);
    onPendingChange(false);
  }

  async function act(input: BrowserActionInput) {
    const signal = scope.current?.signal;
    if (!signal || signal.aborted || acting.current || previewing.current || busy || !allowed(input.kind)) return;
    const manualFrame = "frameId" in input;
    let refreshFrame = manualFrame;
    acting.current = true;
    setPendingAction(input.kind);
    onPendingChange(true);
    setError("");
    setShareStatus("");
    setShareField(false);
    try {
      const result = await api.browserAction(sessionId, id, { ...input, revision }, signal);
      if (signal.aborted || result.run.id !== id || result.run.sessionId !== sessionId) return;
      update(result.run);
      setObservation(result.page && result.run.controller === "user" ? { revision: result.run.revision, page: result.page } : undefined);
      setRef("");
      setText("");
      if (input.kind === "navigate" || input.kind === "takeover" || input.kind === "return") setURL(undefined);
      if ((input.kind === "observe" && result.page) || input.kind === "close") setReview(undefined);
    } catch (failure) {
      if (signal.aborted) return;
      if (previewRevoked(failure)) setPreviewReset((value) => value + 1);
      setError(manualFrame && failure instanceof APIError && failure.status === 409 && failure.code === "stale_reference"
        ? "网页画面已改变。请查看新预览后再操作。" : browserError(failure));
      const changed = failure instanceof APIError && (failure.status === 409 || failure.status === 404);
      if (changed) {
        refreshFrame = true;
        const unknown = failure.status === 409 && failure.code === "outcome_unknown";
        if (unknown) setReview("refresh");
        setObservation(undefined);
        setRef("");
        setText("");
        try {
          const next = await api.browserRun(sessionId, id, signal);
          if (!signal.aborted && next.id === id && next.sessionId === sessionId) {
            update(next);
            if (unknown) setReview(next.controller === "user" ? "observe" : undefined);
          }
        } catch {
          if (!signal.aborted) await refresh();
        }
      }
    } finally {
      if (!signal.aborted) {
        if (refreshFrame) setPreviewSequence((value) => value + 1);
        finishAction();
      }
    }
  }

  async function reloadForReview() {
    const signal = scope.current?.signal;
    if (!signal || signal.aborted || acting.current) return;
    acting.current = true;
    setPendingAction("refresh");
    onPendingChange(true);
    try {
      const next = await api.browserRun(sessionId, id, signal);
      if (!signal.aborted && next.id === id && next.sessionId === sessionId) {
        update(next);
        setReview(next.controller === "user" ? "observe" : undefined);
      }
    } catch (failure) {
      if (!signal.aborted) setError(browserError(failure));
    } finally {
      if (!signal.aborted) finishAction();
    }
  }

  const changePreviewBusy = useCallback((active: boolean) => {
    previewing.current = active;
    setPreviewProgress({ key: previewKey, busy: active });
  }, [previewKey]);

  function submitURL(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const targetURL = url?.trim();
    if (!targetURL || busy || !allowed("navigate")) return;
    let destination: URL;
    try {
      destination = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(targetURL) ? targetURL : `https://${targetURL}`);
      if (!["http:", "https:"].includes(destination.protocol) || destination.username || destination.password) throw new Error();
    } catch {
      setError("请输入有效的网址。");
      return;
    }
    event.currentTarget.querySelector("input")?.blur();
    void act({ kind: "navigate", url: destination.href });
  }

  /** Phones show the page's text and elements in their own sheet; wider screens show them under the picture. */
  function readPage() {
    if (phone) setPageInfo(true);
    void act({ kind: "observe" });
  }

  async function sharePage() {
    if (!location || !fresh || pending) return;
    setShareField(false);
    setShareStatus("");
    const url = location.href;
    try {
      if (typeof navigator.share === "function" && (!navigator.canShare || navigator.canShare({ url }))) {
        await navigator.share({ url });
        return;
      }
    } catch (failure) {
      if (failure instanceof DOMException && failure.name === "AbortError") return;
    }
    try {
      await navigator.clipboard.writeText(url);
      setShareStatus("链接已复制。");
    } catch {
      setShareField(true);
      setShareStatus("无法访问剪贴板，请手动复制链接。");
    }
  }

  async function stopWork() {
    if (!canStopWork) return;
    setConfirm(undefined);
    await act({ kind: "stop_task" });
  }

  function submitText(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!editable || !text.trim() || busy || !allowed("type")) return;
    event.currentTarget.querySelector("input")?.blur();
    void act({ kind: "type", ref: target.ref, text });
  }

  return (
    <div ref={viewer} className={`relative flex min-h-0 min-w-0 flex-1 flex-col ${cloud ? "bg-[#070708]" : ""}`} aria-label="浏览器窗口"
      onPointerDownCapture={() => { keyboardNavigation.current = false; if (!hidden) revealControls(); }} onFocusCapture={revealControls}
      onKeyDownCapture={() => { keyboardNavigation.current = true; revealControls(); }}>
      {hidden && <button type="button" aria-label="显示浏览器控件" data-testid="browser-reveal-controls"
        className="absolute inset-0 z-30 cursor-default bg-transparent" onClick={(event) => { event.stopPropagation(); revealControls(); }} /> }
      <header data-viewer-controls style={{ opacity: hidden ? 0 : 1, pointerEvents: hidden ? "none" : undefined }} className={`relative z-10 motion-safe:transition-opacity motion-safe:duration-200 shrink-0 text-white ${cloud ? "bg-[#070708]" : "border-b border-white/10 bg-[#182322]"}`}>
        <BrowserViewerHeader title={heading} subtitle={subtitle} close={close} locked={pending} cloud={cloud}
          trailing={<div className={cloud ? "justify-self-end flex items-center justify-end overflow-visible rounded-full border border-white/10 bg-[#28282a] empty:hidden" : "flex items-center justify-end gap-1"}>
            {ownsWindow ? <Button type="button" size="icon-lg" variant="ghost" aria-label="交还助理" title="交还助理" disabled={busy || !allowed("return")}
              onClick={() => void act({ kind: "return" })} className={cloud ? "rounded-full text-white hover:bg-white/10 hover:text-white" : "rounded-xl bg-emerald-200 text-emerald-950 hover:bg-emerald-100 hover:text-emerald-950"}>
              <Check aria-hidden="true" className={cloud ? "size-6!" : "size-5"} />
            </Button> : location && !(cloud && ended) && <Button type="button" variant="ghost" size="icon-lg" aria-label="分享网页链接" disabled={!fresh || pending}
              onClick={() => void sharePage()} className="rounded-full text-white hover:bg-white/10 hover:text-white">
              <Glyph name="share" size={22} />
            </Button>}
            {(run.allowedActions.includes("close") || ownsWindow && (run.allowedActions.includes("observe") || location) || cloud && ownsWindow && run.allowedActions.includes("navigate")) && <DropdownMenu.Root open={menuOpen} onOpenChange={(open) => { setMenuOpen(open); if (open) setKeysShown(false); }}>
              <DropdownMenu.Trigger asChild>
                <Button type="button" variant="ghost" size="icon-lg" aria-label="更多浏览器操作" title="更多浏览器操作" className="rounded-full text-white hover:bg-white/10 hover:text-white">
                  <Glyph name="more" size={26} />
                </Button>
              </DropdownMenu.Trigger>
              <DropdownMenu.Portal>
                <DropdownMenu.Content align="end" sideOffset={8} collisionPadding={12} data-theme="dark" aria-label="浏览器操作"
                  className={cn(pressMenuPanel, "z-[90] max-h-(--radix-dropdown-menu-content-available-height) min-w-52 overflow-y-auto")}>
                  {keysShown ? <>
                    <DropdownMenu.Item className={cn(pressMenuRow, "font-medium")} onSelect={(event) => { event.preventDefault(); setKeysShown(false); }}><ChevronLeft aria-hidden="true" className="size-[18px]" />浏览器按键</DropdownMenu.Item>
                    {keyOptions.map(({ key, label }) => <DropdownMenu.Item key={key} className={cn(pressMenuRow, "ps-[42px]")}
                      disabled={!pageKeys || !pageKeys.field && key !== "Tab" && key !== "Escape"} onSelect={() => pageKeys?.press(key)}>{label}</DropdownMenu.Item>)}
                  </> : <>
                    {requestFocusedInput && ownsWindow && run.allowedActions.includes("navigate") && <DropdownMenu.Item className={pressMenuRow}
                      onSelect={() => setNavigationOpen((open) => !open)}><Compass aria-hidden="true" className="size-[18px]" />{navigationOpen ? "隐藏地址栏" : "显示地址栏"}</DropdownMenu.Item>}
                    {ownsWindow && pageKeys && <DropdownMenu.Item className={pressMenuRow} onSelect={(event) => { event.preventDefault(); setKeysShown(true); }}>
                      <Command aria-hidden="true" className="size-[18px]" />浏览器按键<ChevronRight aria-hidden="true" className="ms-auto size-4 opacity-50" /></DropdownMenu.Item>}
                    {ownsWindow && run.allowedActions.includes("observe") && <DropdownMenu.Item className={pressMenuRow} disabled={busy || !allowed("observe")}
                      onSelect={readPage}><FileSearch aria-hidden="true" className="size-[18px]" />读取当前页面</DropdownMenu.Item>}
                    {ownsWindow && location && <DropdownMenu.Item className={pressMenuRow} disabled={!fresh || pending}
                      onSelect={() => void sharePage()}><Glyph name="share" size={18} />分享</DropdownMenu.Item>}
                    {run.allowedActions.includes("close") && <DropdownMenu.Item className={cn(pressMenuRow, "text-rose-300")} disabled={busy || !allowed("close")}
                      onSelect={() => setConfirm("close")}><LogOut aria-hidden="true" className="size-[18px]" />关闭窗口</DropdownMenu.Item>}
                  </>}
                </DropdownMenu.Content>
              </DropdownMenu.Portal>
            </DropdownMenu.Root>}
          </div>} />
        {ownsWindow && (!requestFocusedInput || navigationOpen) && run.allowedActions.includes("navigate") && <form className="mx-auto flex max-w-5xl items-center gap-2 px-4 pb-2" onSubmit={submitURL}>
          {(run.allowedActions.includes("back") || run.allowedActions.includes("forward")) && historyControls.map(({ kind, icon: Icon, label }) => <Button key={kind} type="button"
            variant="ghost" size="icon-lg" title={label} aria-label={label} disabled={busy || !allowed(kind)} onClick={() => void act({ kind })}
            className="w-8 rounded-full text-white hover:bg-white/20 hover:text-white"><Icon aria-hidden="true" className="size-5!" /></Button>)}
          <FieldLabel htmlFor={`${formID}-url`} className="sr-only">网址</FieldLabel>
          <Input id={`${formID}-url`} type="text" inputMode="url" enterKeyHint="go" autoCapitalize="none" autoComplete="off" spellCheck={false}
            placeholder="输入网址" value={address} onFocus={() => { setAddressFocused(true); if (url === undefined && location) setURL(location.href); }}
            onBlur={() => { setAddressFocused(false); if (url === location?.href) setURL(undefined); }} onChange={(event) => setURL(event.target.value)} disabled={busy || !allowed("navigate")}
            className="h-11 min-w-0 flex-1 rounded-[12px] border-transparent bg-white/14 px-3.5 text-[17px] text-white placeholder:text-white/55 dark:bg-white/14" />
          {addressFocused || url !== undefined || !run.allowedActions.includes("reload")
            ? <Button type="submit" size="icon-lg" variant="ghost" aria-label="打开网址" title="打开网址" className="rounded-[11px] bg-white/14 text-white hover:bg-white/20 hover:text-white"
              disabled={busy || !allowed("navigate") || !url?.trim()}><ArrowRight aria-hidden="true" className="size-5!" /></Button>
            : <Button type="button" aria-label="重新载入网页" title="重新载入网页" variant="ghost" size="icon-lg"
              className="w-8 rounded-full text-white hover:bg-white/20 hover:text-white" disabled={busy || !allowed("reload")} onClick={() => void act({ kind: "reload" })}>
              <RotateCw aria-hidden="true" className="size-5!" />
            </Button>}
        </form>}
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className={cloud ? "relative mx-auto flex min-h-full flex-col gap-2" : "mx-auto flex min-h-full max-w-6xl flex-col gap-2.5 px-2 py-2 sm:px-5 sm:py-3"}>
          {!onDevice && run.controller === "assistant" && run.status !== "closed" && run.status !== "failed" && run.status !== "interrupted" && (
            <div data-viewer-controls style={{ opacity: hidden ? 0 : 1, pointerEvents: hidden ? "none" : undefined }} className={cloud ? "absolute inset-x-3.5 top-3.5 z-10 flex min-h-12 min-w-0 items-center justify-between gap-3 rounded-full border border-white/16 bg-[#292929] ps-3 pe-2 text-white" : "flex min-w-0 items-center justify-between gap-3 rounded-xl bg-white/6 px-3 py-1.5 text-white"}>
              <span className="flex min-w-0 items-center gap-2 text-sm font-medium">{cloud && <AssistantPortrait className="size-7" />}{run.status === "waiting_for_user" ? "助理请求你接管浏览器" : workCompleted ? "助理已完成" : "助理正在操作"}</span>
              {run.allowedActions.includes("takeover") && <Button type="button" size="sm" className={cloud ? "h-[34px] rounded-full bg-[#158bed] px-4 text-[15px] font-semibold text-white hover:bg-[#299bf7] dark:bg-[#158bed] dark:text-white" : "rounded-lg bg-emerald-200 text-emerald-950 hover:bg-emerald-100 dark:bg-emerald-200 dark:text-emerald-950"}
                disabled={busy || !allowed("takeover")} onClick={() => void act({ kind: "takeover" })}>接管</Button>}
            </div>
          )}
          {cloud && (pendingAction === "takeover" || pendingAction === "return") && <div role="status" aria-label={heading} className="absolute inset-0 z-20 grid place-items-center bg-black/25">
            <LoaderCircle aria-hidden="true" className="size-7 text-white motion-safe:animate-spin" /></div>}
          {pending && !cloud && <p role="status" className="flex items-center gap-2 text-sm text-stone-600 dark:text-stone-300">
            <LoaderCircle aria-hidden="true" className="size-4 motion-safe:animate-spin" />
            {pendingAction === "takeover" ? "正在等待浏览器安全移交控制权…" : pendingAction === "return" ? "正在恢复助理控制…" : pendingAction === "stop" || pendingAction === "stop_task" ? "正在停止助理任务…" : "正在处理浏览器操作…"}
          </p>}
          {run.reason && !(cloud && ended && keepPreview) && <p className="text-sm wrap-anywhere text-stone-600 dark:text-stone-300">{browserReasonText(run.reason)}</p>}
          {shareStatus && <p role="status" className="text-sm">{shareStatus}</p>}
          {shareField && location && <Input aria-label="网页链接" value={location.href} readOnly onFocus={(event) => event.currentTarget.select()} />}
          {(loadError || error || review) && <Failure message={loadError || error || conflictLabels.outcome_unknown} />}
          {loadError && <Button type="button" size="sm" variant="outline" className="self-start" disabled={pending}
            onClick={() => void refresh()}>重试读取状态</Button>}
          {review === "refresh" && <Button type="button" size="sm" variant="outline" className="self-start" disabled={pending}
            onClick={() => void reloadForReview()}>重新读取窗口</Button>}
          {phone && review === "observe" && <Button type="button" size="sm" variant="outline" className="self-start" disabled={busy || !allowed("observe")}
            onClick={readPage}>读取当前页面</Button>}
          {keepPreview || streamMode ? <BrowserPreview key={`${sessionId}:${id}:${previewReset}`} sessionID={sessionId} runID={id} viewerID={viewerID} pending={pending}
            requestKey={previewKey} canPreview={canPreview} streamMode={streamMode} requestFocusedInput={requestFocusedInput} cloud={cloud} ended={ended} reported={reported}
            closeStream={pendingAction === "return" || pendingAction === "close"}
            revision={revision} canType={ownsWindow && !review && fresh && run.allowedActions.includes("insert_text")}
            canKey={ownsWindow && !review && fresh && run.allowedActions.includes("key")}
            canDrag={ownsWindow && !review && fresh && run.allowedActions.includes("pointer_drag")}
            canCopy={ownsWindow && !review && fresh && run.allowedActions.includes("clipboard_copy")}
            canPaste={ownsWindow && !review && fresh && run.allowedActions.includes("clipboard_paste")}
            onRun={update} onStreamNotice={receiveStreamNotice}
            canClick={allowed("pointer_click")} canScroll={allowed("scroll")} onInput={(input) => void act(input)}
            setBusy={changePreviewBusy} setReady={setPreviewReady} setKeys={setPageKeys} refreshRun={refresh} /> : !loadError && <div className="flex min-h-40 flex-col items-center justify-center gap-2 rounded-xl bg-white px-5 text-center text-stone-600 dark:bg-[#262626] dark:text-stone-300">
            {run.status === "starting" || run.status === "running" ? <LoaderCircle aria-hidden="true" className="size-6 motion-safe:animate-spin" /> : <Globe aria-hidden="true" className="size-6" />}
            <p role="status">{run.status === "starting" ? "正在启动浏览器…" : onDevice && run.availability
              ? run.availability === "offline" ? "设备已离线" : run.deviceLease === "active" ? "助理已获得此设备网页的操作授权" : "请在 iOS 设备上打开窗口"
              : browserStatuses[run.status]}</p>
            {onDevice && run.availability === "online" && run.deviceLease !== "active" &&
              <p className="text-sm">{run.deviceLease === "expired" ? "如需继续，请在设备上重新授权。" : "在设备上授权后，助理可以操作当前网页。"}</p>}
          </div>}
          {!phone && (run.allowedActions.includes("observe") || ownsWindow && (run.allowedActions.includes("navigate") || page)) && (!requestFocusedInput || !streamMode || review || navigationOpen || page) &&
            <details data-viewer-controls onToggle={(event) => setAuxiliaryOpen(event.currentTarget.open)}
              style={{ opacity: hidden ? 0 : 1, pointerEvents: hidden ? "none" : undefined }} open={!streamMode || Boolean(review) || Boolean(page) ? true : undefined} className="rounded-xl border border-white/10 bg-white/4 px-3 py-2">
              <summary className="cursor-pointer text-xs font-medium text-stone-300">页面辅助操作</summary>
              <div className="mt-3 flex flex-col gap-3">
                {run.allowedActions.includes("observe") && <Button type="button" size="sm" variant="outline" className="self-start"
                  disabled={busy || !allowed("observe")} onClick={() => void act({ kind: "observe" })}>观察页面</Button>}
                {ownsWindow && (run.allowedActions.includes("navigate") || page) && (
                  <div className="flex min-w-0 flex-col gap-3">
                    {!page && <p className="text-sm text-stone-600 dark:text-stone-300">先观察页面即可操作页面元素。</p>}
                    {page && (
                      <div className="flex min-w-0 flex-col gap-3">
                        {page.text && <details className="rounded-xl border p-2.5 text-sm">
                          <summary className="cursor-pointer">页面文字</summary>
                          <p className="mt-2 max-h-48 overflow-y-auto whitespace-pre-wrap wrap-anywhere text-stone-600 dark:text-stone-300">{page.text}</p>
                        </details>}
                        {page.truncated && <p className="text-xs text-stone-600 dark:text-stone-300">页面内容或元素已截断。</p>}
                        {elements.length > 0 ? <form className="flex min-w-0 flex-col gap-2" onSubmit={submitText}>
                          <FieldGroup className="gap-2">
                            <Field>
                              <FieldLabel htmlFor={`${formID}-element`}>页面元素</FieldLabel>
                              <select id={`${formID}-element`} className="h-9 min-w-0 rounded-lg border bg-white px-2 text-sm focus-visible:outline-2 dark:bg-[#262626]"
                                value={target?.ref ?? ""} onChange={(event) => { setRef(event.target.value); setText(""); }}>
                                <option value="">选择元素</option>
                                {elements.map((element) => <option key={element.ref} value={element.ref}>{element.name || element.role} · {element.role} ({element.ref})</option>)}
                              </select>
                            </Field>
                            {run.allowedActions.includes("type") && <Field>
                              <FieldLabel htmlFor={`${formID}-text`}>输入内容</FieldLabel>
                              <Input id={`${formID}-text`} enterKeyHint="done" value={text} onChange={(event) => setText(event.target.value)} disabled={busy || !allowed("type") || !editable} />
                            </Field>}
                          </FieldGroup>
                          <div className="flex flex-wrap gap-2">
                            {run.allowedActions.includes("click") && <Button type="button" variant="outline" size="sm" disabled={busy || !allowed("click") || !target}
                              onClick={() => { if (target) void act({ kind: "click", ref: target.ref }); }}>点击元素</Button>}
                            {run.allowedActions.includes("type") && <Button type="submit" variant="outline" size="sm" disabled={busy || !allowed("type") || !editable || !text.trim()}>输入文本</Button>}
                          </div>
                        </form> : <p className="text-sm text-stone-600 dark:text-stone-300">此页面没有可操作元素。</p>}
                      </div>
                    )}
                  </div>
                )}
              </div>
            </details>}
        </div>
      </div>

      {canStopWork && <footer data-viewer-controls style={{ opacity: hidden ? 0 : 1, pointerEvents: hidden ? "none" : undefined }} className={`shrink-0 px-3 pt-2 pb-[max(8px,env(safe-area-inset-bottom))] ${cloud ? "bg-[#070708]" : "border-t border-white/10 bg-[#182322]"}`}>
        <Button type="button" disabled={busy} onClick={() => setConfirm("stop")}
          className={cloud ? "mx-auto flex h-11 w-full rounded-full border-white/16 bg-[#242426] text-[17px] text-white hover:bg-[#38383a] dark:bg-[#28282a] dark:text-white" : "mx-auto flex h-10 w-full max-w-lg rounded-xl bg-white/10 text-white hover:bg-white/16 dark:bg-white/10 dark:text-white dark:hover:bg-white/16"}>停止任务</Button>
      </footer>}
      {confirm && <ConfirmSheet theme="dark" title={confirm === "stop" ? "停止这个任务？" : "关闭这个浏览器窗口？"}
        message={confirm === "stop" ? "会停止发起此窗口的任务。已经执行的操作可能保留。" : "关闭后会结束当前浏览器窗口。"}
        action={confirm === "stop" ? "停止任务" : "关闭窗口"} close={() => setConfirm(undefined)}
        confirm={() => { if (confirm === "stop") void stopWork(); else { setConfirm(undefined); void act({ kind: "close" }); } }} />}
      {pageInfo && <PageInfoSheet page={page} reading={pendingAction === "observe"} busy={busy} error={error} read={allowed("observe") ? readPage : undefined}
        click={allowed("click") ? (ref) => void act({ kind: "click", ref }) : undefined}
        type={allowed("type") ? (ref, text) => void act({ kind: "type", ref, text }) : undefined} close={() => setPageInfo(false)} />}
    </div>
  );
}

/** The keys the page takes right now, for the viewer's menu. `field`: one of its text fields has the focus. */
type PageKeys = { field: boolean; press: (key: BrowserStreamKey) => void };

type FramePoint = { x: number; y: number; scale: number };

function framePoint(image: HTMLImageElement, expectedURL: string | undefined, size: { width: number; height: number } | undefined, clientX: number, clientY: number): FramePoint | undefined {
  if (!expectedURL || image.currentSrc !== expectedURL || !image.complete || !image.naturalWidth || !image.naturalHeight) return;
  return contentPoint(size?.width ?? image.naturalWidth, size?.height ?? image.naturalHeight, image.getBoundingClientRect(), clientX, clientY);
}

function scrollDelta(value: number) {
  return Math.max(-4096, Math.min(4096, Math.round(value)));
}

function BrowserPreview({ sessionID, runID, viewerID, requestKey, canPreview, streamMode, requestFocusedInput, cloud, ended, reported, closeStream, revision, pending, canClick, canScroll, canType, canKey, canDrag, canCopy, canPaste, onInput, onRun, onStreamNotice, setBusy, setReady, setKeys, refreshRun }: {
  sessionID: string;
  runID: string;
  viewerID: string;
  requestKey: string;
  canPreview: boolean;
  streamMode?: BrowserStreamMode;
  requestFocusedInput: boolean;
  cloud: boolean;
  ended: boolean;
  /** What was last reported of the room for the page. */
  reported: RefObject<{ width: number; height: number } | undefined>;
  closeStream: boolean;
  revision: number;
  pending: boolean;
  canClick: boolean;
  canScroll: boolean;
  canType: boolean;
  canKey: boolean;
  canDrag: boolean;
  canCopy: boolean;
  canPaste: boolean;
  onInput: (input: BrowserFrameInput) => void;
  onRun: (run: BrowserRun) => void;
  onStreamNotice: (value: { kind: "rejected" | "outcome_unknown"; code?: string }) => void;
  setBusy: (busy: boolean) => void;
  setReady: (ready: boolean) => void;
  setKeys: (keys?: PageKeys) => void;
  refreshRun: () => Promise<void>;
}) {
  const [imageURL, setImageURL] = useState<string>();
  const [media, setMedia] = useState<StreamPicture>();
  const [binding, setBinding] = useState<{ id: string; key: string; size?: { width: number; height: number } }>();
  const [staticControl, setStaticControl] = useState(false);
  const [keyboardOpen, setKeyboardOpen] = useState(false);
  const [dragMode, setDragMode] = useState(false);
  const [clipNotice, setClipNotice] = useState("");
  const [copiedText, setCopiedText] = useState<string>();
  const [pasteText, setPasteText] = useState<string>();
  const [readingClipboard, setReadingClipboard] = useState(false);
  const [failure, setFailure] = useState("");
  const [retry, setRetry] = useState(0);
  const [loading, setLoading] = useState(false);
  const frame = useRef<HTMLImageElement>(null);
  const area = useRef<HTMLDivElement>(null);
  const keyboardField = useRef<HTMLTextAreaElement>(null);
  const shownURL = useRef<string>(undefined);
  const liveCommitted = useRef(false);
  const clipboardGeneration = useRef(0);
  const pasteTarget = useRef<StreamPicture>(undefined);
  const usedFrame = useRef<string>(undefined);
  const gesture = useRef<{ id: number; frameId: string; x: number; y: number; point: FramePoint; picture?: StreamPicture }>(undefined);
  const replaceImage = useCallback((url?: string) => {
    if (shownURL.current) URL.revokeObjectURL(shownURL.current);
    shownURL.current = url;
    setImageURL(url);
  }, []);
  const stream = useBrowserStream({
    sessionID, runID, revision, mode: staticControl || closeStream ? undefined : streamMode, requestFocusedInput,
    viewport() {
      const box = area.current;
      if (!cloud || !box?.clientWidth) return;
      // Taking over keeps the size the window was opened with, so the page does not rearrange under the finger.
      if (reported.current?.width !== box.clientWidth) {
        reported.current = { width: box.clientWidth, height: Math.max(1, Math.min(box.clientHeight, window.innerHeight - 140)) };
      }
      return reported.current;
    },
    onFrame(picture) {
      liveCommitted.current = true;
      replaceImage(picture.url);
      setMedia(picture);
      setBinding(undefined);
    },
    onRun, onNotice: onStreamNotice,
    onReceipt: (receipt) => directKeyboard.receive(receipt),
    onFocusLost: (id) => directKeyboard.revoke(id),
    onCopy(text) {
      if (!canCopy || streamMode !== "control" || closeStream || staticControl) return;
      if (!text) { setClipNotice("网页没有可复制的选中文本。"); return; }
      const generation = clipboardGeneration.current;
      void (async () => {
        try {
          await navigator.clipboard.writeText(text);
          if (generation === clipboardGeneration.current) setClipNotice("选中文本已复制。");
        } catch {
          if (generation !== clipboardGeneration.current) return;
          setCopiedText(text);
          setClipNotice("无法写入剪贴板，请手动复制选中文本。");
        }
      })();
    },
    onDenied() {
      replaceImage(undefined);
      setMedia(undefined);
      setBinding(undefined);
      void refreshRun();
    },
  });
  const streaming = Boolean(streamMode && !staticControl && !closeStream);
  const preloadPNG = streaming && stream.status === "connecting" && !imageURL;
  const readPNG = !closeStream && canPreview && (!streaming || stream.status === "fallback" || preloadPNG);
  const interactive = (!streamMode || staticControl) && (canClick || canScroll);
  const loadKey = `${requestKey}:${retry}:${interactive}`;
  const liveInput = streaming && streamMode === "control" && stream.status === "ready" && !pending && !stream.pending && media?.header.interactive
    && media.connectionID === stream.connectionID && media.header.revision === revision && media.url === imageURL ? media : undefined;
  const pointerFrame = canClick || canScroll || canDrag ? liveInput?.header.frameId : undefined;
  const frameId = pointerFrame ?? (readPNG && !pending && interactive && binding?.key === loadKey ? binding.id : undefined);
  const frameSize = liveInput?.header ?? binding?.size;
  const controlReady = streaming && streamMode === "control" && stream.status === "ready";
  const focusedControl = controlReady && stream.focusedInput;
  const directKeyboard = useRemoteKeyboard({
    active: focusedControl, connectionID: stream.connectionID, revision, picture: liveInput, canType, canKey, canPaste,
    send: stream.input, onLimit: () => setClipNotice(conflictLabels.input_too_large),
  });

  const pressKey = useRef(directKeyboard.press);
  useLayoutEffect(() => { pressKey.current = directKeyboard.press; });
  const takesKeys = focusedControl && canKey && Boolean(liveInput);
  const { hasFocus } = directKeyboard;
  useEffect(() => { setKeys(takesKeys ? { field: hasFocus, press: (key) => pressKey.current(key) } : undefined); }, [setKeys, takesKeys, hasFocus]);
  useEffect(() => () => setKeys(undefined), [setKeys]);

  useLayoutEffect(() => { pasteTarget.current = canPaste ? liveInput : undefined; }, [canPaste, liveInput]);

  useEffect(() => {
    clipboardGeneration.current += 1;
    setClipNotice("");
    setCopiedText(undefined);
    setPasteText(undefined);
    setReadingClipboard(false);
    return () => { clipboardGeneration.current += 1; };
  }, [controlReady, stream.connectionID]);

  useEffect(() => {
    if (streamMode !== "control") {
      setStaticControl(false);
      setKeyboardOpen(false);
      setDragMode(false);
    }
  }, [streamMode]);

  useEffect(() => {
    if (!readPNG) setBusy(stream.pending);
  }, [readPNG, setBusy, stream.pending]);

  useEffect(() => () => {
    if (shownURL.current) URL.revokeObjectURL(shownURL.current);
    shownURL.current = undefined;
  }, []);

  useEffect(() => {
    setBinding(undefined);
    if (!readPNG) {
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    let timer: number;
    setLoading(true);
    setFailure("");
    setBusy(true);
    async function load(attempt = 0) {
      let candidateURL: string | undefined;
      try {
        const result = interactive ? await api.browserFrame(sessionID, runID, viewerID, controller.signal)
          : { png: await api.browserPreview(sessionID, runID, controller.signal), frameId: undefined, width: undefined, height: undefined };
        if (controller.signal.aborted || preloadPNG && liveCommitted.current) return;
        if (result.png.type !== "image/png") throw new Error("浏览器预览响应无效。");
        candidateURL = URL.createObjectURL(result.png);
        const candidate = new Image();
        candidate.src = candidateURL;
        await candidate.decode();
        if (controller.signal.aborted || preloadPNG && liveCommitted.current) return;
        replaceImage(candidateURL);
        setMedia(undefined);
        candidateURL = undefined;
        if (result.frameId) setBinding({ id: result.frameId, key: loadKey, size: result.width && result.height ? { width: result.width, height: result.height } : undefined });
      } catch (error) {
        if (controller.signal.aborted) return;
        if (error instanceof APIError && error.code === "busy" && attempt < 2) {
          timer = window.setTimeout(() => void load(attempt + 1), (attempt + 1) * 250);
          return;
        }
        if (previewRevoked(error)) {
          replaceImage(undefined);
          setMedia(undefined);
        }
        setFailure(browserError(error));
        if (error instanceof APIError && error.status === 409) void refreshRun();
      } finally {
        if (candidateURL) URL.revokeObjectURL(candidateURL);
      }
      if (!controller.signal.aborted) {
        setLoading(false);
        setBusy(false);
      }
    }
    timer = window.setTimeout(() => void load(), 0);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
      setBusy(false);
    };
  }, [sessionID, runID, viewerID, interactive, loadKey, preloadPNG, readPNG, refreshRun, replaceImage, setBusy]);

  const stablePreview = Boolean(imageURL) && !loading && !failure && !stream.pending
    && (!streaming || stream.status === "ready" || stream.status === "fallback");
  useEffect(() => { setReady(stablePreview); }, [setReady, stablePreview]);
  useEffect(() => () => setReady(false), [setReady]);

  const send = useCallback((input: BrowserFrameInput) => {
    if (pending || usedFrame.current === input.frameId) return;
    if (liveInput && liveInput.header.frameId === input.frameId) {
      const { frameId: _frame, ...action } = input;
      if (stream.input(liveInput, action)) usedFrame.current = input.frameId;
      return;
    }
    if (!interactive || binding?.id !== input.frameId || binding.key !== loadKey) return;
    usedFrame.current = input.frameId;
    onInput(input);
  }, [binding, interactive, liveInput, loadKey, onInput, pending, stream.input]);

  useEffect(() => {
    const current = frame.current;
    if (!current || !frameId || !canScroll) return;
    function wheel(event: WheelEvent) {
      if (!current || !frameId) return;
      const point = framePoint(current, imageURL, frameSize, event.clientX, event.clientY);
      if (!point || current.dataset.interactive !== "true" || event.ctrlKey) return;
      event.preventDefault();
      const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? current.clientHeight : 1;
      const deltaX = scrollDelta(event.deltaX * unit / point.scale);
      const deltaY = scrollDelta(event.deltaY * unit / point.scale);
      if (deltaX || deltaY) send({ kind: "scroll", frameId, x: point.x, y: point.y, deltaX, deltaY });
    }
    current.addEventListener("wheel", wheel, { passive: false });
    return () => current.removeEventListener("wheel", wheel);
  }, [frameId, frameSize, imageURL, canScroll, send]);

  function startGesture(event: PointerEvent<HTMLImageElement>) {
    if (!event.isPrimary || event.button !== 0 || !frameId || usedFrame.current === frameId) return;
    const point = framePoint(event.currentTarget, imageURL, frameSize, event.clientX, event.clientY);
    if (!point) return;
    gesture.current = { id: event.pointerId, frameId, x: event.clientX, y: event.clientY, point, picture: liveInput };
    event.currentTarget.setPointerCapture(event.pointerId);
  }

  function finishGesture(event: PointerEvent<HTMLImageElement>) {
    const start = gesture.current;
    if (!start || start.id !== event.pointerId) return;
    gesture.current = undefined;
    if (start.picture) {
      if (!liveInput || start.picture.connectionID !== liveInput.connectionID || start.picture.header.revision !== liveInput.header.revision
        || start.picture.header.tabId !== liveInput.header.tabId || start.picture.header.width !== liveInput.header.width
        || start.picture.header.height !== liveInput.header.height) return;
    } else if (start.frameId !== frameId) return;
    const dx = start.x - event.clientX;
    const dy = start.y - event.clientY;
    const { x, y, scale } = start.point;
    if (Math.hypot(dx, dy) >= 6) {
      if (dragMode && canDrag && start.picture) {
        const destination = framePoint(event.currentTarget, imageURL, frameSize, event.clientX, event.clientY);
        if (destination) stream.input(start.picture, { kind: "pointer_drag", x, y, toX: destination.x, toY: destination.y });
        return;
      }
      if (!canScroll) return;
      const deltaX = scrollDelta(dx / scale);
      const deltaY = scrollDelta(dy / scale);
      if (deltaX || deltaY) {
        if (start.picture) stream.input(start.picture, { kind: "scroll", x, y, deltaX, deltaY });
        else send({ kind: "scroll", frameId: start.frameId, x, y, deltaX, deltaY });
      }
    } else if (canClick) {
      const tap = framePoint(event.currentTarget, imageURL, frameSize, event.clientX, event.clientY);
      if (!tap) return;
      if (liveInput && start.picture) {
        const actionId = stream.input(liveInput, { kind: "pointer_click", x: tap.x, y: tap.y });
        if (actionId && focusedControl) directKeyboard.beginClick(actionId, editableAt(liveInput.header, tap.x, tap.y));
      } else send({ kind: "pointer_click", frameId: start.frameId, x, y });
    }
  }

  async function pasteFromClipboard() {
    if (!canPaste || !liveInput || readingClipboard) return;
    const focusID = focusedControl ? directKeyboard.focusID() : undefined;
    if (focusedControl && !focusID) return;
    const generation = clipboardGeneration.current;
    const initial = liveInput;
    setClipNotice("");
    setReadingClipboard(true);
    try {
      const text = await navigator.clipboard.readText();
      if (generation !== clipboardGeneration.current) return;
      if (!text) { setClipNotice("剪贴板没有文本。"); return; }
      const target = pasteTarget.current;
      if (target?.connectionID !== initial.connectionID || target.header.tabId !== initial.header.tabId || target.header.revision !== initial.header.revision
        || focusedControl && focusID !== directKeyboard.focusID() || !stream.input(target, { kind: "clipboard_paste", text }, focusID)) {
        if (!focusedControl) setPasteText(text);
        setClipNotice(focusedControl ? "网页输入框已变化，请再次点按后粘贴。" : "网页已更新，请确认后再发送粘贴。");
      }
    } catch {
      if (generation === clipboardGeneration.current) {
        setPasteText("");
        setClipNotice(focusedControl ? "无法读取剪贴板，请使用系统粘贴。" : "无法读取剪贴板，请手动粘贴到下方输入框。");
      }
    } finally {
      if (generation === clipboardGeneration.current) setReadingClipboard(false);
    }
  }

  function toggleKeyboard() {
    if (focusedControl) { directKeyboard.toggle(); return; }
    if (keyboardOpen) { setKeyboardOpen(false); return; }
    // Focus within the user gesture so mobile browsers can show their keyboard.
    flushSync(() => setKeyboardOpen(true));
    keyboardField.current?.focus({ preventScroll: true });
  }

  const DragIcon = cloud ? Hand : MousePointer2;
  const controlButton = cloud ? "rounded-full text-white hover:bg-white/10 hover:text-white aria-pressed:bg-white/16 aria-expanded:bg-white/16 [&_svg]:size-[23px]!" :
    "rounded-lg text-stone-100 hover:bg-white/10 hover:text-white aria-pressed:bg-emerald-200 aria-pressed:text-emerald-950 aria-expanded:bg-emerald-200 aria-expanded:text-emerald-950";

  return (
    <figure className={`flex min-w-0 flex-1 flex-col ${cloud ? "gap-0" : "gap-2"}`}>
      <div ref={area} className={`flex min-h-28 flex-1 items-center justify-center overflow-hidden ${cloud ? "bg-[#070708]" : "rounded-[18px] border border-white/10 bg-[#101616]"}`}>
        {imageURL ? <img ref={frame} src={imageURL} alt="当前浏览器窗口截图" draggable={false}
          data-interactive={Boolean(frameId)}
          onMouseDown={(event) => { if (focusedControl && directKeyboard.open) event.preventDefault(); }}
          onPointerDown={startGesture} onPointerUp={finishGesture} onPointerCancel={() => { gesture.current = undefined; }}
          className={`block w-full object-contain ${cloud ? "bg-[#070708]" : "bg-[#101616]"} ${keyboardOpen && !focusedControl ? "max-h-[max(110px,calc(var(--sprout-browser-height,100dvh)-355px))]" : cloud ? "max-h-[max(110px,calc(var(--sprout-browser-height,100dvh)-140px))]" : "max-h-[max(110px,calc(var(--sprout-browser-height,100dvh)-245px))]"} ${frameId && (canScroll || canDrag && dragMode) ? "touch-none" : ""} ${frameId && (canClick || canDrag) ? "cursor-pointer" : ""}`} />
          : <div className="flex min-h-44 items-center justify-center text-stone-400" aria-hidden="true">
            {loading || stream.status === "connecting" ? <LoaderCircle className="size-6 motion-safe:animate-spin" /> : <Globe className="size-7" />}
          </div>}
      </div>
      <div className={cloud && (ended && !failure || streaming && stream.status === "ready") ? "sr-only" : "flex min-h-8 items-center justify-between gap-2 px-1"}>
        <figcaption className="flex items-center gap-1.5 text-xs text-stone-300">
          <span aria-hidden="true" className={streaming && stream.status === "ready" ? "size-1.5 rounded-full bg-emerald-300" : "size-1.5 rounded-full bg-stone-500"} />
          {streaming && stream.status === "ready" ? "实时画面" : ended ? "网页最后的截图" : "窗口预览"}
        </figcaption>
        {(!streaming || stream.status === "fallback") && <Button type="button" size="sm" variant="quiet" disabled={!readPNG || loading || pending}
          onClick={() => setRetry((value) => value + 1)}>刷新预览</Button>}
      </div>
      {loading && !(cloud && ended) && <p role="status" className="text-sm text-muted-foreground">{imageURL ? "正在更新预览" : "正在读取预览"}</p>}
      {failure && <p className="text-sm text-muted-foreground">{imageURL ? "预览暂未更新。" : "预览暂不可用。"}{failure}</p>}
      {streaming && stream.status === "connecting" && <p role="status" className="text-sm text-muted-foreground">正在连接实时画面</p>}
      {staticControl && <Button type="button" size="sm" variant="outline" className="self-start" onClick={() => setStaticControl(false)}>恢复实时画面</Button>}
      {streaming && (stream.status === "fallback" || stream.status === "denied") && <div className="flex flex-col gap-2">
        <p role="status" className="text-sm text-muted-foreground">{stream.status === "denied" ? "实时画面权限不可用。" : "实时画面已断开。"}</p>
        <Button type="button" variant="outline" className="min-h-11 w-full rounded-full" onClick={stream.reconnect}>重新连接实时画面</Button>
        {stream.status === "fallback" && streamMode === "control" && (canClick || canScroll) && canPreview &&
          <Button type="button" variant="outline" className="min-h-11 w-full rounded-full" onClick={() => setStaticControl(true)}>改用静态控制</Button>}
      </div>}
      {focusedControl && directKeyboard.element}
      {controlReady && <div className={cloud ? "mx-auto flex w-full max-w-md flex-col items-center gap-2 bg-[#070708] px-2 pt-2 pb-[max(10px,env(safe-area-inset-bottom))]" : "mx-auto flex w-full max-w-md flex-col items-center gap-2 rounded-2xl bg-[#182322] p-2"}>
        <div role="toolbar" aria-label="浏览器控制" className={cloud ? "flex items-center rounded-full border border-white/10 bg-[#28282a] px-1.5" : "flex items-center gap-1 rounded-xl border border-white/10 bg-[#243330] p-1"}
          onMouseDown={(event) => { if (focusedControl && directKeyboard.open) event.preventDefault(); }}>
          {(canType || canKey) && <Button type="button" variant="ghost" size="icon-lg" aria-label="远程键盘" title={focusedControl && !directKeyboard.hasFocus ? "请先点网页输入框" : "远程键盘"} aria-expanded={focusedControl ? directKeyboard.open : keyboardOpen}
            disabled={focusedControl && !directKeyboard.hasFocus} className={controlButton} onClick={toggleKeyboard}><Keyboard aria-hidden="true" /></Button>}
          {canDrag && <Button type="button" variant="ghost" size="icon-lg" aria-label="拖选网页内容" title="拖选网页内容" aria-pressed={dragMode}
            className={controlButton} onClick={() => setDragMode((value) => !value)}><DragIcon aria-hidden="true" /></Button>}
          {canCopy && <Button type="button" variant="ghost" size="icon-lg" aria-label="复制网页选中文本" title="复制网页选中文本" disabled={!liveInput}
            className={controlButton}
            onClick={() => { if (liveInput && stream.input(liveInput, { kind: "clipboard_copy" })) { setClipNotice(""); setCopiedText(undefined); } }}><Glyph name="copy" size={18} /></Button>}
          {canPaste && <Button type="button" variant="ghost" size="icon-lg" aria-label="粘贴到网页" title="粘贴到网页" disabled={!liveInput || readingClipboard || focusedControl && !directKeyboard.hasFocus}
            className={controlButton}
            onClick={() => void pasteFromClipboard()}><Clipboard aria-hidden="true" /></Button>}
        </div>
        {!focusedControl && keyboardOpen && (canType || canKey) && <StreamKeyboard field={keyboardField} canType={canType} canKey={canKey}
          ready={Boolean(liveInput)} send={(action) => Boolean(liveInput && stream.input(liveInput, action))} />}
      </div>}
      {controlReady && clipNotice && <p role="status" className="text-sm text-muted-foreground">{clipNotice}</p>}
      {controlReady && canCopy && copiedText && <Textarea aria-label="可复制的网页文本" value={copiedText} readOnly rows={2}
        onFocus={(event) => event.currentTarget.select()} />}
      {controlReady && !focusedControl && canPaste && pasteText !== undefined && <form aria-label="手动粘贴到网页" className="flex flex-col items-start gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          if (liveInput && pasteText && stream.input(liveInput, { kind: "clipboard_paste", text: pasteText })) { setPasteText(undefined); setClipNotice(""); }
        }}>
        <Textarea aria-label="手动粘贴内容" value={pasteText} rows={2} onChange={(event) => setPasteText(event.currentTarget.value)} />
        <Button type="submit" variant="outline" size="sm" disabled={!liveInput || !pasteText}>发送粘贴</Button>
      </form>}
    </figure>
  );
}

const keyOptions: { key: BrowserStreamKey; label: string }[] = [
  { key: "Enter", label: "回车" }, { key: "Tab", label: "制表" }, { key: "Backspace", label: "退格" },
  { key: "Delete", label: "删除" }, { key: "Escape", label: "退出" }, { key: "ArrowUp", label: "向上" },
  { key: "ArrowDown", label: "向下" }, { key: "ArrowLeft", label: "向左" }, { key: "ArrowRight", label: "向右" },
  { key: "Home", label: "行首" }, { key: "End", label: "行末" },
  { key: "PageUp", label: "向上翻页" }, { key: "PageDown", label: "向下翻页" },
];

function StreamKeyboard({ field, canType, canKey, ready, send }: {
  field: RefObject<HTMLTextAreaElement | null>;
  canType: boolean;
  canKey: boolean;
  ready: boolean;
  send: (action: BrowserStreamInput) => boolean;
}) {
  const [text, setText] = useState("");
  const [key, setKey] = useState<BrowserStreamKey>("Enter");
  const composing = useRef(false);
  const fieldID = useId();

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canType || !ready || composing.current || !text) return;
    if (send({ kind: "insert_text", text })) {
      setText("");
    }
  }

  return <section className="w-full rounded-xl border border-white/10 bg-white/4 p-2" aria-label="远程键盘">
    {canType && <form className="flex items-end gap-2" onSubmit={submit}>
      <FieldLabel htmlFor={fieldID} className="sr-only">输入到网页</FieldLabel>
      <Textarea ref={field} id={fieldID} rows={1} className="min-h-10 resize-none border-white/15 bg-[#293734] text-white placeholder:text-stone-300 dark:bg-[#293734]" placeholder="输入到网页" value={text} onChange={(event) => setText(event.currentTarget.value)}
        onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }} />
      <Button type="submit" size="sm" disabled={!ready || !text}>发送文本</Button>
    </form>}
    {canKey && <div className="mt-2 flex flex-wrap items-center gap-2">
      <label className="sr-only" htmlFor={fieldID + "-key"}>远程按键</label>
      <select id={fieldID + "-key"} className="h-8 rounded-lg border px-2 text-sm" value={key}
        onChange={(event) => setKey(event.currentTarget.value as BrowserStreamKey)}>
        {keyOptions.map(({ key, label }) => <option key={key} value={key}>{label}</option>)}
      </select>
      <Button type="button" size="sm" variant="outline" disabled={!ready} onClick={() => send({ kind: "key", key })}>发送按键</Button>
    </div>}
  </section>;
}
