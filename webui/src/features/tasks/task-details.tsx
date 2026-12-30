import { useCallback, useEffect, useRef, useState } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, api, newRequestID, observeConversationEvents } from "@/client/api";
import type { Task, TaskRun } from "@/client/api";
import { errorMessage, formatState } from "@/client/format";
import { TaskSheet, isRunning, latestRun } from "./task-sheet";
import { formatTaskTime, scheduleSummary } from "./task-time";
import { isPhone } from "@/lib/phone";
import { Button } from "@/components/ui/button";
import { cardAction, cardControl, cardOverlay, desktopCard } from "@/components/ui/desktop-card";
import { Glyph } from "@/components/ui/glyph";
import { Switch } from "@/components/ui/switch";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

/** The desktop shows five runs at first and five more per “查看更多”, fetching a page only when the loaded ones run out. */
const runStep = 5;
const stackedAction = "flex h-11 w-full shrink-0 items-center justify-center rounded-full px-5 text-[15px] font-medium outline-none focus-visible:ring-2 focus-visible:ring-sky-700 disabled:opacity-50";

const runStates: Record<string, { label: string; dot: string }> = {
  succeeded: { label: "成功", dot: "bg-emerald-600 dark:bg-emerald-400" },
  failed: { label: "失败", dot: "bg-rose-600 dark:bg-rose-400" },
  cancelled: { label: "已取消", dot: "bg-stone-400 dark:bg-[#8e8e93]" },
  skipped: { label: "已跳过", dot: "bg-stone-400 dark:bg-[#8e8e93]" },
  running: { label: "运行中", dot: "bg-stone-400 motion-safe:animate-pulse dark:bg-[#8e8e93]" },
  queued: { label: "已排队", dot: "bg-stone-400 motion-safe:animate-pulse dark:bg-[#8e8e93]" },
};

function RunRow({ run, timeZone }: { run: TaskRun; timeZone?: string }) {
  const state = runStates[run.state] ?? { label: formatState(run.state), dot: "bg-stone-400 dark:bg-[#8e8e93]" };
  const notes = [
    run.trigger === "manual" ? "手动运行" : undefined,
    run.deliveryState && run.deliveryState !== "delivered" ? formatState(run.deliveryState) : undefined,
  ].filter(Boolean);
  return <li className="flex items-center gap-2 py-1.5">
    <span aria-hidden="true" className={cn("size-2 shrink-0 rounded-full", state.dot)} />
    <span className="flex min-w-0 flex-1 items-center gap-1 truncate text-[12px] leading-4 text-[#686a6d] dark:text-[#adadad]">
      <span>{state.label}</span>
      {notes.map((note) => <span key={note} className="truncate">· {note}</span>)}
    </span>
    <time dateTime={run.scheduledAt} className="shrink-0 text-[11px] leading-[13px] text-[#686a6d] tabular-nums dark:text-[#adadad]">
      {formatTaskTime(run.scheduledAt, timeZone)}
    </time>
  </li>;
}

/**
 * The desktop task details: a 420-wide card with the “已定时” tag beside the round close button, the title and the
 * schedule in words, a switch that turns the task on and off, the “运行记录” list, then 在聊天中编辑, 立即运行 and 删除
 * under each other. Delete asks again in a 380-wide card stacked on top. Phones show the same task as `TaskSheet`.
 */
export function TaskDetails({ sessionID, id, title, directoryRevision, close, edit, changed }: {
  sessionID: string;
  id: string;
  title: string;
  directoryRevision?: number;
  close: () => void;
  edit?: (task: Task) => boolean | void;
  changed?: () => void;
}) {
  const [phone] = useState(isPhone);
  const [historyError, setHistoryError] = useState("");
  const [loadedTask, setTask] = useState<Task>();
  const task = loadedTask?.id === id && loadedTask.sessionId === sessionID ? loadedTask : undefined;
  const [missing, setMissing] = useState(false);
  const [history, setHistory] = useState<TaskRun[]>();
  const [next, setNext] = useState<string>();
  const [shown, setShown] = useState(runStep);
  const [expanded, setExpanded] = useState(true);
  const [instruction, setInstruction] = useState(false);
  const [reading, setReading] = useState(false);
  const [readError, setReadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [removeError, setRemoveError] = useState("");
  const request = useRef<AbortController>(undefined);
  const paged = useRef(false);
  const confirmed = useRef(false);
  const actionsUnavailable = busy || !task;
  const removable = Boolean(task && !task.archivedAt);
  /** The value the switch was moved to, until the service answers. */
  const [requested, setRequested] = useState<boolean>();
  const [starting, setStarting] = useState(false);
  const pausable = task?.state === "scheduled" || task?.state === "paused";
  const enabled = requested ?? task?.state !== "paused";
  const running = isRunning(latestRun(history));

  const read = useCallback(async () => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setReading(true);
    try {
      const [item, page] = await Promise.all([
        api.task(sessionID, id, controller.signal), api.taskRuns(sessionID, id, undefined, controller.signal),
      ]);
      if (controller.signal.aborted || item.id !== id || item.sessionId !== sessionID) return;
      setTask(item);
      setMissing(false);
      setHistory((old) => paged.current ? [...page.runs, ...(old ?? []).filter((run) => !page.runs.some(({ id }) => id === run.id))] : page.runs);
      if (!paged.current) setNext(page.nextCursor);
      setReadError("");
    } catch (failure) {
      if (!controller.signal.aborted) {
        if (failure instanceof APIError && failure.status === 404) {
          setTask(undefined);
          setMissing(true);
          setReadError("");
        } else setReadError(errorMessage(failure));
      }
    } finally {
      if (request.current === controller) {
        request.current = undefined;
        setReading(false);
      }
    }
  }, [sessionID, id]);

  useEffect(() => {
    let timer: number | undefined;
    function readSoon() {
      if (timer === undefined) timer = window.setTimeout(() => { timer = undefined; void read(); }, 80);
    }
    void read();
    const close = directoryRevision === undefined ? observeConversationEvents(sessionID, (event) => {
      if (event.type === "task.updated" && event.data && typeof event.data === "object"
        && "taskId" in event.data && event.data.taskId === id) readSoon();
    }, readSoon) : undefined;
    window.addEventListener("online", readSoon);
    return () => {
      close?.();
      request.current?.abort();
      request.current = undefined;
      window.removeEventListener("online", readSoon);
      window.clearTimeout(timer);
    };
  }, [sessionID, id, directoryRevision, read]);

  // A run's end is not always followed by a task event.
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => { if (document.visibilityState === "visible" && !request.current) void read(); }, 3000);
    return () => window.clearInterval(timer);
  }, [running, read]);

  async function runNow() {
    if (actionsUnavailable || confirmed.current || starting || running || !task || task.archivedAt) return;
    setStarting(true);
    setActionError("");
    try {
      await api.runTask(sessionID, id, newRequestID());
      await read();
    } catch (failure) {
      setActionError(failure instanceof APIError && failure.status === 409 ? errorMessage(failure) : "未能开始运行。请重试。");
    } finally {
      setStarting(false);
    }
  }

  function retry() {
    if (!request.current) void read();
  }

  async function pause(paused: boolean) {
    if (confirmed.current || actionsUnavailable || !task || task.archivedAt) return;
    confirmed.current = true;
    setBusy(true);
    setRequested(!paused);
    setActionError("");
    try {
      const next = await api.changeTaskPause(sessionID, id, paused);
      if (next.id === id && next.sessionId === sessionID) {
        setTask(next);
        changed?.();
      }
    } catch (failure) {
      setActionError(errorMessage(failure));
    } finally {
      confirmed.current = false;
      setBusy(false);
      setRequested(undefined);
      void read();
    }
  }

  async function removeTask() {
    if (!removable || confirmed.current) return;
    confirmed.current = true;
    setBusy(true);
    setRemoveError("");
    try {
      await api.deleteTask(sessionID, id);
      changed?.();
      setConfirming(false);
      close();
    } catch (failure) {
      setRemoveError(failure instanceof APIError && failure.status === 404 ? "这项任务已被删除。" : "任务没有删除成功，请重试。");
    } finally {
      confirmed.current = false;
      setBusy(false);
    }
  }

  async function readOlder() {
    if (loadingMore || !next) return false;
    setLoadingMore(true);
    setHistoryError("");
    try {
      const page = await api.taskRuns(sessionID, id, next);
      paged.current = true;
      setHistory((old) => [...(old ?? []), ...page.runs.filter((item) => !(old ?? []).some(({ id }) => id === item.id))]);
      setNext(page.nextCursor);
      return true;
    } catch (failure) {
      setHistoryError(errorMessage(failure));
      return false;
    } finally {
      setLoadingMore(false);
    }
  }

  async function seeMore() {
    if (loadingMore) return;
    if (shown >= (history?.length ?? 0) && next && !await readOlder()) return;
    setShown((count) => count + runStep);
  }

  const name = task?.title || title;
  const tag = !task ? "已定时" : task.archivedAt ? "已删除" : task.state === "scheduled" ? "已定时" : formatState(task.state);
  const runs = history?.slice(0, shown) ?? [];
  const hasMore = Boolean(history && (shown < history.length || next));

  if (phone) return <TaskSheet task={task} name={name} missing={missing} readError={readError} reading={reading} retry={retry}
    history={history} more={Boolean(next)} loadMore={() => void readOlder()} loadingMore={loadingMore} historyError={historyError} edit={edit}
    enabled={enabled} setEnabled={(value) => void pause(!value)} run={() => void runNow()} running={running} starting={starting} busy={busy} actionError={actionError}
    remove={() => void removeTask()} removing={busy} removeError={removeError} clearRemoveError={() => setRemoveError("")} close={close} />;
  return <Dialog open onOpenChange={(open) => { if (!open && !busy) close(); }}>
    <DialogContent showCloseButton={false} overlayProps={cardOverlay} className={cn(desktopCard, "max-h-[88dvh] max-w-[420px] overflow-y-auto p-5")}>
      <div className="mb-4 flex items-center justify-between gap-3">
        <span className={cn("inline-block rounded-[6px] px-3 py-1 text-[13px] leading-[18px] font-semibold",
          task?.state === "scheduled" || !task ? "bg-[#111112] text-white dark:bg-[#f4f4f4] dark:text-[#171717]"
            : "bg-[#f3f4f5] text-[#686a6d] dark:bg-[#2c2c2e] dark:text-[#adadad]")}>{tag}</span>
        <DialogClose asChild>
          <button type="button" aria-label="关闭" title="关闭" className={cardControl}><Glyph name="close" size={20} /></button>
        </DialogClose>
      </div>

      {missing ? <>
        <DialogTitle className="pr-0 text-[17px] leading-[22px]">找不到任务</DialogTitle>
        <DialogDescription className="mt-1 text-[15px] leading-5 text-[#686a6d] dark:text-[#adadad]">这项任务不会再自动运行。</DialogDescription>
      </> : !task ? <>
        <DialogTitle className="pr-0 text-[17px] leading-[22px] wrap-anywhere">{name || "定时任务"}</DialogTitle>
        <DialogDescription className="sr-only">定时任务详情</DialogDescription>
        {readError ? <div className="mt-3 flex flex-col items-start gap-2">
          <Failure message={readError} />
          <Button type="button" variant="secondary" size="sm" className="rounded-full" disabled={reading} onClick={retry}>
            {reading ? "正在读取任务" : "重试"}
          </Button>
        </div> : <Loading page />}
      </> : <>
        {readError && <div role="alert" className="mb-3 flex items-center justify-between gap-3 rounded-[8px] bg-[#f3f4f5] py-1 ps-3 pe-1 text-[13px] leading-[18px] text-[#111112] dark:bg-[#2c2c2e] dark:text-[#f4f4f4]">
          无法刷新这项任务。
          <Button type="button" variant="quiet" size="sm" className="text-[#111112] dark:text-[#f4f4f4]" disabled={reading} onClick={retry}>重试</Button>
        </div>}
        <DialogTitle className={cn("pr-0 text-[17px] leading-[22px] wrap-anywhere", !enabled && "opacity-50")}>{name}</DialogTitle>
        <DialogDescription className="mt-1 text-[15px] leading-5 text-[#686a6d] dark:text-[#adadad]">
          {task.mode === "followup" ? "跟进 · " : ""}{scheduleSummary(task)}
        </DialogDescription>
        {task.summary && <p className="mt-2 text-[15px] leading-[22px] wrap-anywhere text-[#111112] dark:text-[#f4f4f4]">{task.summary}</p>}
        {!task.archivedAt && pausable && <div className="mt-4 flex min-h-12 items-center justify-between gap-3 rounded-[14px] bg-[#f3f4f5] px-3.5 py-2.5 dark:bg-[#2c2c2e]">
          <span aria-hidden="true" className="text-[14px] leading-5">{enabled ? "已启用" : "已暂停"}</span>
          <Switch compact checked={enabled} label="启用任务" disabled={actionsUnavailable} change={(value) => void pause(!value)} />
        </div>}
        {(actionError || historyError) && <div className="mt-3"><Failure message={actionError || historyError} /></div>}

        {task.text !== task.title && <section className="mt-4 flex flex-col" aria-label="完整内容">
          <button type="button" aria-expanded={instruction} onClick={() => setInstruction((open) => !open)}
            className="flex items-center gap-1 self-start py-1 text-[13px] leading-[18px] font-medium text-[#686a6d] transition-colors outline-none hover:text-[#111112] focus-visible:underline dark:text-[#adadad] dark:hover:text-[#f4f4f4]">
            完整内容
            <Glyph name="chevron.down" size={14} className={cn("transition-transform duration-200 ease-out", !instruction && "-rotate-90")} />
          </button>
          {instruction && <p className="mt-1 max-h-60 shrink-0 overflow-y-auto overscroll-contain rounded-[10px] bg-[#f3f4f5] p-3 text-[13px] leading-5 whitespace-pre-wrap wrap-anywhere text-[#111112] dark:bg-[#2c2c2e] dark:text-[#f4f4f4]">{task.text}</p>}
        </section>}

        <section className="mt-4 flex flex-col" aria-label="运行记录">
          <button type="button" aria-expanded={expanded} onClick={() => setExpanded((open) => !open)}
            className="flex items-center gap-1 self-start py-1 text-[13px] leading-[18px] font-medium text-[#686a6d] transition-colors outline-none hover:text-[#111112] focus-visible:underline dark:text-[#adadad] dark:hover:text-[#f4f4f4]">
            运行记录
            <Glyph name="chevron.down" size={14} className={cn("transition-transform duration-200 ease-out", !expanded && "-rotate-90")} />
          </button>
          {expanded && <div className="mt-1">
            {!history ? <Loading />
              : history.length === 0 ? <p className="py-2 text-[12px] leading-4 text-[#686a6d] dark:text-[#adadad]">还未运行</p>
              : <div className="max-h-60 min-h-0 overflow-y-auto overscroll-contain pe-2">
                <ol>{runs.map((run) => <RunRow key={run.id} run={run} timeZone={task.timeZone} />)}</ol>
                {hasMore && <Button type="button" variant="quiet" size="sm" className="w-full text-[#111112] dark:text-[#f4f4f4]"
                  disabled={loadingMore} onClick={() => void seeMore()}>{loadingMore ? "正在加载…" : "查看更多"}</Button>}
              </div>}
          </div>}
        </section>

        {removable && <div className="mt-6 flex flex-col gap-2">
          {edit && <button type="button" className={cn(cardAction, "shrink-0")} disabled={busy}
            onClick={() => { if (edit(task) === false) setActionError("暂时无法打开任务所属会话，请重试。"); }}>在聊天中编辑</button>}
          <button type="button" className={cn(stackedAction, "bg-[#efefef] hover:bg-[#e6e6e6] dark:bg-[#333335] dark:hover:bg-[#3c3c3f]")} disabled={actionsUnavailable || starting || running}
            onClick={() => void runNow()}>{running ? "正在运行" : "立即运行"}</button>
          <button type="button" className={cn(stackedAction, "text-[#d70015] hover:bg-black/5 dark:text-[#ff6961] dark:hover:bg-white/8")} disabled={actionsUnavailable}
            onClick={() => { setRemoveError(""); setConfirming(true); }}>删除</button>
        </div>}
      </>}

      {confirming && <Dialog open onOpenChange={(open) => { if (!open && !busy) setConfirming(false); }}>
        <DialogContent showCloseButton={false} overlayProps={cardOverlay} className={cn(desktopCard, "max-w-[380px] p-5")}>
          <div className="mb-3 flex items-center justify-between gap-3">
            <DialogTitle className="pr-0 text-[17px] leading-[22px]">删除任务？</DialogTitle>
            <DialogClose asChild>
              <button type="button" aria-label="关闭" title="关闭" disabled={busy} className={cardControl}><Glyph name="close" size={20} /></button>
            </DialogClose>
          </div>
          <DialogDescription className="text-[15px] leading-5 wrap-anywhere text-[#111112] dark:text-[#f4f4f4]">
            删除后，“{name}”不会再运行。
          </DialogDescription>
          {removeError && <div className="mt-3"><Failure message={removeError} /></div>}
          <div className="mt-5 grid grid-cols-2 gap-2">
            <Button type="button" variant="secondary" className="w-full rounded-full" disabled={busy} onClick={() => setConfirming(false)}>取消</Button>
            <Button type="button" variant="destructive" className="w-full rounded-full" disabled={busy} onClick={() => void removeTask()}>
              {busy ? "正在删除…" : "删除"}
            </Button>
          </div>
        </DialogContent>
      </Dialog>}
    </DialogContent>
  </Dialog>;
}
