import { Check, Globe } from "@/components/ui/icons";
import { useEffect, useId, useRef, useState } from "react";
import { APIError, api, observeConversationEvents } from "@/client/api";
import { Button } from "@/components/ui/button";
import { KeptPicture } from "@/components/ui/kept-picture";
import { browserEnded, browserStatusLabel, pageHost } from "./browser-status";
import { useBrowserViewerOpen } from "./browser-viewer-state";

/** What each card last showed, so one that scrolls back into view starts from there. */
const shown = new Map<string, { status: string; ended: boolean; available: boolean; url?: string; phonePage?: string }>();

function remember(id: string, change: Partial<{ status: string; ended: boolean; available: boolean; url: string; phonePage: string }>) {
  const last = shown.get(id);
  if (change.url && last?.url && last.url !== change.url) URL.revokeObjectURL(last.url);
  shown.delete(id);
  shown.set(id, { status: "", ended: false, available: false, ...last, ...change });
  const [oldest, value] = shown.entries().next().value!;
  if (shown.size <= 20) return;
  if (value.url) URL.revokeObjectURL(value.url);
  shown.delete(oldest);
}

export function BrowserReferenceCard({ sessionID, id, title, summary, detailOpen, open, radius }: {
  radius: string;
  sessionID: string;
  id: string;
  title: string;
  summary?: string;
  detailOpen: boolean;
  open: () => void;
}) {
  const card = useRef<HTMLLIElement>(null);
  const statusID = useId();
  const [visible, setVisible] = useState(false);
  const [status, setStatus] = useState(() => shown.get(id)?.status ?? "");
  const [ended, setEnded] = useState(() => shown.get(id)?.ended ?? false);
  const [preview, setPreview] = useState(() => shown.get(id)?.url ?? "");
  const [previewAvailable, setPreviewAvailable] = useState(() => shown.get(id)?.available ?? false);
  const [phonePage, setPhonePage] = useState(() => shown.get(id)?.phonePage ?? "");
  const [previewFailed, setPreviewFailed] = useState(false);
  const viewerOpen = useBrowserViewerOpen(sessionID, id);
  const previewVisible = visible && !detailOpen && !viewerOpen;

  useEffect(() => {
    const element = card.current;
    if (!element) return;
    if (typeof IntersectionObserver === "undefined") { setVisible(true); return; }
    const observer = new IntersectionObserver(([entry]) => setVisible(entry.isIntersecting), { rootMargin: "600px 0px" });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (!visible) return;
    let request: AbortController | undefined;
    let retry: number | undefined;

    async function readPreview(signal: AbortSignal, attempt = 0) {
      if (signal.aborted) return;
      try {
        const png = await api.browserPreview(sessionID, id, signal);
        if (signal.aborted) return;
        if (png.type !== "image/png") { setPreviewFailed(true); return; }
        // The previous picture stays until this one is there.
        const url = URL.createObjectURL(png);
        remember(id, { url });
        setPreview(url);
      } catch (failure) {
        if (signal.aborted) return;
        if (!(failure instanceof APIError)) { setPreviewFailed(true); return; }
        if (failure.status === 409 && failure.code === "unavailable") {
          void refresh(false);
          return;
        }

        const busy = failure.status === 409 && failure.code === "busy";
        const temporarilyUnavailable = failure.status === 503 &&
          (failure.code === "network_unavailable" || failure.code === "preview_unavailable");
        if (attempt < 2 && (busy || temporarilyUnavailable)) {
          const delay = (busy ? 300 : 600) * (attempt + 1);
          retry = window.setTimeout(() => void readPreview(signal, attempt + 1), delay);
        } else {
          setPreviewFailed(true);
        }
      }
    }

    async function refresh(previewAllowed = true) {
      request?.abort();
      window.clearTimeout(retry);
      setPreviewFailed(false);
      const controller = new AbortController();
      request = controller;
      const { signal } = controller;
      try {
        const run = await api.browserRun(sessionID, id, signal);
        if (signal.aborted) return;
        if (run.sessionId !== sessionID || run.id !== id) {
          setStatus("状态暂不可用");
          setPreviewFailed(true);
          return;
        }
        const label = browserStatusLabel(run) ?? "状态暂不可用";
        const over = browserEnded(run.status);
        setStatus(label);
        setEnded(over);
        const canPreview = (run.status === "ready" || run.status === "waiting_for_user" || over) && run.allowedActions.includes("preview");
        setPreviewAvailable(canPreview);
        const page = run.runtime === "device" && run.url ? run.url : "";
        setPhonePage(page);
        remember(id, { status: label, ended: over, available: canPreview, phonePage: page });
        if (previewAllowed && previewVisible && canPreview) {
          await readPreview(signal);
        } else if (!previewAllowed) {
          setPreviewFailed(true);
        }
      } catch {
        if (!signal.aborted) {
          setStatus("状态暂不可用");
          setPreviewFailed(true);
        }
      }
    }

    const reload = () => { void refresh(); };
    reload();
    const stop = observeConversationEvents(sessionID, (event) => {
      if (event.type === "browser.updated" && event.data && typeof event.data === "object"
          && "runId" in event.data && event.data.runId === id) reload();
    }, (connected) => { if (connected) reload(); });
    window.addEventListener("online", reload);
    return () => {
      stop();
      request?.abort();
      window.clearTimeout(retry);
      window.removeEventListener("online", reload);
    };
  }, [sessionID, id, visible, previewVisible]);

  // The service never sees the title of a page on the phone, so its site names it.
  const taskTitle = title !== "浏览器" ? title : pageHost(phonePage) || summary;
  const reopens = ended && pageHost(phonePage) !== "";
  return <li ref={card} className="w-full min-w-0">
    <Button type="button" variant="ghost" aria-label={`查看浏览器任务 ${title}`} aria-describedby={status ? statusID : undefined} onClick={() => { if (reopens) window.open(phonePage, "_blank", "noopener,noreferrer"); else open(); }}
      style={{ borderRadius: radius }} className="flex h-auto w-full min-w-0 flex-col items-stretch gap-3 bg-[#e8e9e9] px-[14px] pt-[11px] pb-[14px] text-start whitespace-normal hover:bg-[#e0e3e2] dark:bg-[#2c2e2d] dark:hover:bg-[#333735]">
      <span className="flex min-w-0 items-center gap-2.5">
        <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center rounded-lg bg-[#e8f7e4] text-[#49a841] dark:bg-[#25472c] dark:text-[#a1e096]">
          <span className="relative">
            <Globe className="size-[19px]" strokeWidth={1.8} />
            {status === "已完成" && <Check className="absolute -end-0.5 -bottom-0.5 size-[11px] rounded-full bg-[#e8f7e4] dark:bg-[#25472c]" strokeWidth={2.6} />}
          </span>
        </span>
        <span className="min-w-0 flex-1 wrap-anywhere">
          <span className="block text-[15px] font-semibold leading-5">浏览器</span>
          <span className="flex min-w-0 flex-wrap gap-x-1 text-[14px] font-normal leading-5 text-[#626667] dark:text-stone-300">
            {status && <span id={statusID}>{status}</span>}
            {status && taskTitle && <span aria-hidden="true">·</span>}
            {taskTitle && <span className="min-w-0 truncate">{taskTitle}</span>}
          </span>
        </span>
      </span>
      {previewAvailable && <span className="relative grid aspect-[1.92] w-full place-items-center overflow-hidden rounded-lg bg-white dark:bg-[#222524]">
        {preview ? <KeptPicture src={preview} onError={() => { setPreview(""); setPreviewFailed(true); }} className="absolute inset-0 object-contain" /> : previewVisible && previewFailed ?
          <span className="text-sm font-normal text-stone-600 dark:text-stone-300">暂时无法加载预览</span> :
          <Globe aria-hidden="true" className="size-5 text-stone-400" />}
      </span>}
      <span className="flex min-h-[33px] items-center justify-center rounded-full bg-white/55 px-3 text-center text-[15px] font-semibold dark:bg-white/8">
        {reopens ? "重新打开网页" : ended && !previewAvailable ? "查看浏览器记录" : "打开浏览器"}
      </span>
    </Button>
  </li>;
}
