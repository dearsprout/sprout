import { LoaderCircle } from "lucide-react";
import { ChevronRight, Globe, Maximize2, Plus, RotateCw } from "@/components/ui/icons";
import { useCallback, useEffect, useRef, useState } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, api, newRequestID } from "@/client/api";
import type { BrowserRecords, BrowserRun, BrowserRunList } from "@/client/api";
import { errorMessage, formatDate } from "@/client/format";
import { tapHaptic } from "@/lib/haptics";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { chatSource } from "@/features/activity/chat-source";
import { usePanelRecords } from "@/features/activity/use-panel-records";
import { AssistantPortrait } from "@/features/identity/portrait";
import { BrowserReference } from "./browser-reference";
import { browserStatuses } from "./browser-status";
import { shareableLocation } from "./run-details";

function active(run: Pick<BrowserRun, "status">) {
  return ["starting", "ready", "running", "waiting_for_user"].includes(run.status);
}

const windowEvents = ["browser.updated", "session.renamed", "session.archive_changed", "session.deleted"] as const;

// The last picture of each window (an id is unique only in its chat), so a list that opens again has it at once.
const thumbnails = new Map<string, { revision: number; url: string }>();

/** iOS `BrowserRunThumbnail`: the window's last page in 75 x 48 px, a plain tile until there is one. */
function Thumbnail({ id, sessionId, revision, readable }: { id: string; sessionId: string; revision: number; readable: boolean }) {
  const key = `${sessionId}:${id}`;
  const [url, setURL] = useState(() => thumbnails.get(key)?.url);
  useEffect(() => {
    if (!readable || thumbnails.get(key)?.revision === revision) return;
    const controller = new AbortController();
    api.browserPreview(sessionId, id, controller.signal).then((png) => {
      if (controller.signal.aborted || png.type !== "image/png") return;
      const previous = thumbnails.get(key);
      const next = URL.createObjectURL(png);
      thumbnails.set(key, { revision, url: next });
      setURL(next);
      if (previous) window.setTimeout(() => URL.revokeObjectURL(previous.url), 1000);
    }, () => { /* The tile stays until the next change of the window. */ });
    return () => controller.abort();
  }, [id, key, sessionId, revision, readable]);
  return <span aria-hidden="true" className="h-12 w-[75px] shrink-0 overflow-hidden rounded-[7px] bg-black/5 dark:bg-white/10">
    {url && <img src={url} alt="" className="size-full object-cover" />}
  </span>;
}

/** A page is read while nobody is moving it. */
const still = (status: BrowserRun["status"]) => status !== "running" && status !== "starting";

/** iOS `BrowserEntryIllustration`: a small desktop window on a sky-blue ground, drawn in shares of the card. */
function EntryIllustration() {
  return <div aria-hidden="true" className="absolute inset-0 bg-[#a8d6fc]">
    <span className="absolute start-1.5 top-[5px] flex items-center gap-1 text-black/55"><i className="size-[3px] rounded-full bg-current" /><i className="h-[2.5px] w-[9px] rounded-full bg-current" /></span>
    <div className="absolute top-[17.7%] left-[20%] flex h-[56%] w-[60%] flex-col rounded-[3px] bg-white shadow-[0_1px_4px_#00000014]">
      <div className="flex h-[9px] shrink-0 items-center gap-[3px] ps-[5px]">
        {["#ff5e57", "#ffbd2e", "#29c940"].map((color) => <i key={color} className="size-[3.5px] rounded-full" style={{ backgroundColor: color }} />)}
        <i className="ms-auto h-2 w-[65%] bg-[#ededed]" />
      </div>
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-[7%] pb-[4%]">
        <AssistantPortrait still className="w-[11%] aspect-square" />
        <i className="h-[10%] w-[85%] rounded-full bg-[#ededed]" />
      </div>
    </div>
  </div>;
}

/** Lists the open windows. The desktop leaves out in-app (device) windows, which are opened from the phone and stay there. */
export default function BrowserTasksPanel({ sessionID, foregroundWork, desktop = false }: { sessionID: string; foregroundWork: boolean; desktop?: boolean }) {
  const [list, setList] = useState<BrowserRunList>();
  const [selectedID, setSelectedID] = useState<string>();
  /** A window of another chat, opened here. */
  const [elsewhere, setElsewhere] = useState<BrowserRecords["runs"][number]>();
  const { data: everywhere, refresh: refreshOthers } = usePanelRecords<BrowserRecords>("browser", windowEvents, api.browserRecords);
  const [error, setError] = useState("");
  const request = useRef<AbortController | null>(null);
  const [opening, setOpening] = useState(false);
  const [openError, setOpenError] = useState("");
  // Kept after a failure: trying again with it finds the window if the service did open it.
  const openID = useRef<string>(undefined);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);

  const refresh = useCallback(async () => {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    try {
      const next = await api.browserRuns(sessionID, controller.signal);
      if (!controller.signal.aborted) {
        setList({ ...next, runs: next.runs.filter((run) => run.sessionId === sessionID) });
        setError("");
      }
    } catch (failure) {
      if (!controller.signal.aborted) {
        setError(errorMessage(failure));
      }
    } finally {
      if (request.current === controller) request.current = null;
    }
  }, [sessionID]);

  const hasActiveRuns = list?.runs.some(active) ?? false;
  useEffect(() => {
    void refresh();
    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible") void refresh();
    }, hasActiveRuns || foregroundWork ? 1_500 : 5_000);
    function onVisible() {
      if (document.visibilityState === "visible") void refresh();
    }
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("online", onVisible);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener("online", onVisible);
      request.current?.abort();
      request.current = null;
    };
  }, [refresh, hasActiveRuns, foregroundWork]);

  /** iOS opens its browser on the phone; a page has none, so the window is one of the cloud browser, driven by the user. */
  async function openWindow() {
    if (opening) return;
    setOpening(true);
    setOpenError("");
    const id = openID.current ??= newRequestID();
    try {
      const { run } = await api.openBrowser(sessionID, id);
      openID.current = undefined;
      if (!mounted.current) return;
      setList((current) => current && { ...current, runs: [run, ...current.runs.filter((item) => item.id !== run.id)] });
      setSelectedID(run.id);
    } catch (failure) {
      const ended = failure instanceof APIError && failure.status === 410;
      if (ended) openID.current = undefined;
      if (mounted.current) setOpenError(ended ? "先前的窗口已结束。再次点击可打开新窗口。" : `无法打开浏览器。${errorMessage(failure)}`);
    } finally {
      if (mounted.current) setOpening(false);
    }
  }

  // Only windows still in progress: closed, failed and interrupted runs keep no browser behind them. An open
  // detail reads the full list, so a run that ends while open still shows its final state.
  const visibleRuns = list?.runs.filter((run) => active(run) && !(desktop && run.runtime === "device")) ?? [];

  const others = everywhere?.runs.filter((run) => active(run) && !run.sessionArchived && run.sessionId !== sessionID && !(desktop && run.runtime === "device")) ?? [];
  const total = visibleRuns.length + others.length;

  const viewer = elsewhere ? <BrowserReference key={`${elsewhere.sessionId}:${elsewhere.id}`} sessionID={elsewhere.sessionId} id={elsewhere.id}
    title={elsewhere.title} close={() => { setElsewhere(undefined); void refreshOthers(); }} /> : selectedID && <BrowserReference key={selectedID} sessionID={sessionID} id={selectedID}
    title={list?.runs.find((run) => run.id === selectedID)?.title ?? ""}
    close={() => { setSelectedID(undefined); void refresh(); }} />;

  if (!desktop) return <section aria-label="浏览器任务" className="flex min-w-0 flex-col gap-4 px-4 pt-2 pb-5">
    {(total > 0 || opening) && <div className="flex min-h-[34px] items-center justify-between gap-2">
      <h3 className="text-[17px] leading-[22px] font-semibold">{total + (opening ? 1 : 0)}个浏览器任务</h3>
      {opening ? <LoaderCircle role="status" aria-label="正在启动浏览器" className="size-5 text-[#676c6c] motion-safe:animate-spin dark:text-[#adadad]" />
        : list?.available && <button type="button" aria-label="打开浏览器" onClick={() => void openWindow()} onPointerDown={tapHaptic} className="grid size-[34px] place-items-center active:opacity-60">
          <span className="grid size-6 place-items-center rounded-full bg-black/6 dark:bg-white/10"><Plus aria-hidden="true" className="size-[15px]" strokeWidth={2} /></span>
        </button>}
    </div>}
    {openError && <p role="alert" className="text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]">{openError}</p>}
    {error && <div className="flex flex-col items-start gap-2">
      <p role="alert" className="text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]">无法读取浏览器任务。</p>
      <Button type="button" variant="glass" size="sm" onClick={() => void refresh()}>重试</Button>
    </div>}
    {!list ? !error && <Loading page /> : total === 0 && !opening && (list.available
      ? <div className="relative aspect-[400/260] w-full overflow-hidden rounded-[6px] ring-[0.5px] ring-black/6">
        <EntryIllustration />
        <button type="button" onClick={() => void openWindow()} onPointerDown={tapHaptic}
          className="absolute end-[11px] bottom-3 flex h-8 items-center gap-[7px] rounded-full bg-white/60 px-3 text-[13px] font-semibold text-black/85 backdrop-blur-lg active:opacity-70">
          打开浏览器<Maximize2 aria-hidden="true" className="size-3" strokeWidth={2.2} />
        </button>
      </div>
      : <p className="text-[17px] leading-[23px] text-[#676c6c] dark:text-[#adadad]">当前服务的浏览器不可用。</p>)}
    {opening && <p className="text-[14px] leading-5 font-medium">正在启动浏览器…</p>}
    {total > 0 && <ul className="flex flex-col gap-[22px]">{visibleRuns.map((run) => <li key={run.id} data-browser-run={run.id}>
      <button type="button" className="flex w-full min-w-0 items-center gap-[15px] text-start active:opacity-60" disabled={opening} onClick={() => setSelectedID(run.id)}>
        {run.runtime === "device" ? <span className="min-h-6 truncate text-[14px] leading-6 font-medium">{run.title || "浏览器"}</span> : <>
          <Thumbnail id={run.id} sessionId={run.sessionId} revision={run.revision} readable={run.allowedActions.includes("preview") && still(run.status)} />
          <span className="flex min-w-0 flex-1 flex-col gap-1 text-[15px] leading-5">
            <span className="truncate font-medium">{run.status === "starting" ? "正在启动浏览器…" : run.title || "浏览器"}</span>
            <span className="truncate text-[#676c6c] dark:text-[#adadad]">{shareableLocation(run.url)?.hostname || browserStatuses[run.status]}</span>
          </span>
        </>}
      </button>
    </li>)}{others.map((run) => <li key={`${run.sessionId}:${run.id}`} data-browser-run={run.id}>
      <button type="button" className="flex w-full min-w-0 items-center gap-[15px] text-start active:opacity-60" disabled={opening} onClick={() => setElsewhere(run)}>
        {run.runtime !== "device" && <Thumbnail id={run.id} sessionId={run.sessionId} revision={run.revision} readable={run.previewAvailable && still(run.status)} />}
        <span className="flex min-w-0 flex-1 flex-col gap-1 text-[15px] leading-5">
          <span className="truncate font-medium">{run.title || "浏览器"}</span>
          <span className="truncate text-[#676c6c] dark:text-[#adadad]">{chatSource(run.sessionKind, run.sessionTitle)}</span>
        </span>
      </button>
    </li>)}</ul>}
    {viewer}
  </section>;

  return (
    <section aria-label="浏览器任务" className="flex min-w-0 flex-col gap-3 px-4 pt-2 pb-5">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-base font-semibold">浏览器任务</h3>
        <Button type="button" variant="quiet" size="icon-sm" aria-label="刷新浏览器任务" onClick={() => void refresh()}>
          <RotateCw aria-hidden="true" />
        </Button>
      </div>
      {error && <Failure message={error} />}
      {!list && !error && <Loading page />}
      {list && !list.available && <p className="text-sm text-muted-foreground">服务端浏览器未启用或不可用。</p>}
      {list?.available && total === 0 && <p className="text-sm text-muted-foreground">没有打开的浏览器。你可以在对话中请助理打开网页。</p>}
      {total > 0 && (
        <ul className="flex min-w-0 flex-col divide-y divide-black/8 rounded-2xl bg-white p-1.5 dark:divide-white/10 dark:bg-[#272727]">
          {visibleRuns.map((run) => (
            <li key={run.id} data-browser-run={run.id}>
              <Button type="button" variant="quiet" className="h-auto min-h-14 w-full min-w-0 justify-start gap-2.5 px-2.5 py-2 text-start" onClick={() => setSelectedID(run.id)}>
                <span className="grid size-9 shrink-0 place-items-center rounded-xl bg-emerald-50 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-200">
                  <Globe aria-hidden="true" />
                </span>
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate" title={run.title}>{run.status === "starting" ? "正在启动浏览器…" : run.title || "浏览器窗口"}</span>
                  <span className="truncate text-xs font-normal text-stone-600 dark:text-stone-300">
                    {shareableLocation(run.url)?.hostname && `${shareableLocation(run.url)?.hostname} · `}<time dateTime={run.updatedAt}>{formatDate(run.updatedAt)}</time>
                  </span>
                </span>
                <Badge className="shrink-0" variant={run.status === "waiting_for_user" ? "default" : "secondary"}>{run.controller === "user" && run.status === "ready" ? "你控制" : browserStatuses[run.status]}</Badge>
                <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-stone-400" />
              </Button>
            </li>
          ))}
          {others.map((run) => (
            <li key={`${run.sessionId}:${run.id}`} data-browser-run={run.id}>
              <Button type="button" variant="quiet" className="h-auto min-h-14 w-full min-w-0 justify-start gap-2.5 px-2.5 py-2 text-start" onClick={() => setElsewhere(run)}>
                <span className="grid size-9 shrink-0 place-items-center rounded-xl bg-emerald-50 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-200">
                  <Globe aria-hidden="true" />
                </span>
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate" title={run.title}>{run.title || "浏览器窗口"}</span>
                  <span className="truncate text-xs font-normal text-stone-600 dark:text-stone-300">{chatSource(run.sessionKind, run.sessionTitle)}</span>
                </span>
                <Badge className="shrink-0" variant={run.status === "waiting_for_user" ? "default" : "secondary"}>{browserStatuses[run.status]}</Badge>
                <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-stone-400" />
              </Button>
            </li>
          ))}
        </ul>
      )}
      {viewer}
    </section>
  );
}
