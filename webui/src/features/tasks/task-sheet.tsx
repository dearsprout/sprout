import { ChevronRight } from "@/components/ui/icons";
import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import type { Task, TaskRun } from "@/client/api";
import { formatState } from "@/client/format";
import { BottomSheet, ConfirmSheet, Spinner } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { DetentSheet, SheetCircle } from "@/components/ui/detent-sheet";
import { Glyph } from "@/components/ui/glyph";
import { Switch } from "@/components/ui/switch";
import { activityAPI } from "@/features/activity/activity-api";
import type { ActivityRecord } from "@/features/activity/activity-api";
import { ReportMarkdown } from "@/features/activity/report-markdown";
import { cn } from "@/lib/utils";
import { formatTaskDay, formatTaskTime, scheduleSummary } from "./task-time";

const runLabels: Record<string, string> = {
  completed: "成功", succeeded: "成功", delivered: "成功", failed: "失败", running: "运行中", pending: "等待中", queued: "等待中",
  cancelled: "已取消", suppressed: "已跳过", skipped: "已跳过",
};
const runLabel = (state: string) => runLabels[state] ?? formatState(state);
/** The newest run; a waiting one counts only when it was started by hand. */
export const latestRun = (history?: TaskRun[]) => history?.find((item) => !["pending", "queued"].includes(item.state) || item.trigger === "manual");
export const isRunning = (run?: TaskRun) => Boolean(run && ["running", "pending", "queued"].includes(run.state));

export const action = "flex h-[50px] w-full items-center justify-center gap-2 rounded-full text-[17px] font-semibold active:opacity-70 disabled:opacity-40";
export const card = "overflow-hidden rounded-[24px] bg-black/[0.04] dark:bg-white/8";
export const secondary = "text-[#676c6c] dark:text-[#adadad]";
export const divider = "relative before:absolute before:inset-x-4 before:top-0 before:h-px before:bg-black/10 dark:before:bg-white/12";

export function Row({ day, time, status, open, className }: { day: string; time: string; status: string; open?: () => void; className?: string }) {
  const content = <>
    <span className="min-w-0 flex-1">
      <span className="block text-[17px] leading-[22px]">{day}</span>
      <span className={cn("mt-0.5 block text-[13px] leading-4", secondary)}>{time}</span>
    </span>
    <span className={cn("text-[16px]", secondary)}>{status}</span>
    {open && <ChevronRight aria-hidden="true" className={cn("size-[18px] shrink-0", secondary)} strokeWidth={1.75} />}
  </>;
  const row = cn("flex h-[62px] w-full items-center gap-2 px-4 text-start", className);
  return open ? <button type="button" className={cn(row, "active:bg-black/5 dark:active:bg-white/5")} onClick={open}>{content}</button>
    : <div className={row}>{content}</div>;
}

/**
 * iOS `ScheduleDetail`: the task as a card as high as its content, with the next run, the latest one and the run
 * history behind rows. `TaskDetails` reads and changes the task; this only shows it.
 */
export function TaskSheet({ task, name, missing, readError, reading, retry, history, more, loadMore, loadingMore, historyError, edit, enabled, setEnabled, run: runNow, running, starting, busy, actionError, remove, removing, removeError, clearRemoveError, close }: {
  task?: Task; name: string; missing: boolean; readError: string; reading: boolean; retry: () => void;
  history?: TaskRun[]; more: boolean; loadMore: () => void; loadingMore: boolean; historyError: string;
  edit?: (task: Task) => void; enabled: boolean; setEnabled: (enabled: boolean) => void; run: () => void; running: boolean; starting: boolean; busy: boolean; actionError: string;
  remove: () => void; removing: boolean; removeError: string; clearRemoveError: () => void; close: () => void;
}) {
  const [instruction, setInstruction] = useState(false);
  const [showingRuns, setShowingRuns] = useState(false);
  const [run, setRun] = useState<TaskRun>();
  const [confirming, setConfirming] = useState(false);
  const zone = task?.timeZone;
  const latest = latestRun(history);
  const pausable = task?.state === "scheduled" || task?.state === "paused";
  const blocked = busy || Boolean(readError);
  const label = !task ? "" : task.archivedAt ? "已删除" : task.state === "scheduled" ? "已安排" : formatState(task.state);
  const time = (value?: string) => formatTaskTime(value, zone, "time");
  return <BottomSheet title={name || "定时任务"} description="定时任务详情" grabber={false} close={close} data-testid="task-sheet">
    <SheetCircle label="关闭定时任务" onClick={close} />
    <div className="flex min-w-0 flex-col pb-3">
      {missing ? <>
        <h2 className="pe-12 text-[18px] leading-6 font-semibold">找不到任务</h2>
        <p className={cn("mt-1", secondary)}>这项任务不会再自动运行。</p>
      </> : <>
        {label && <span className="-mt-2.5 self-start rounded-[5px] bg-black/5 px-[9px] text-[13px] leading-[19px] font-medium text-[#101010]/62 dark:bg-white/10 dark:text-[#f4f4f4]/62">{label}</span>}
        {readError && <div className="mt-2.5 flex flex-col items-start gap-1.5 pe-12">
          <p role="alert" className={cn("text-[13px] leading-[18px]", secondary)}>{task ? "任务详情未能更新，当前显示上次读取的信息。" : "无法读取任务详情。"}</p>
          <Button type="button" variant="glass" size="sm" disabled={reading} onClick={retry}>重试</Button>
        </div>}
        <h2 className="mt-2.5 pe-11 text-[18px] leading-6 font-semibold wrap-anywhere">{name || "定时任务"}</h2>
        {!task ? !readError && <Loading page /> : <>
          <p className={cn("mt-0.5 text-[14px] leading-5", secondary)}>{scheduleSummary(task)}</p>
          {task.summary && <p className="mt-2.5 text-[16px] leading-[22px] wrap-anywhere">{task.summary}</p>}
          {!task.archivedAt && pausable && <div className={cn(card, "mt-5 flex min-h-14 items-center justify-between px-4")}>
            <span aria-hidden="true" className="text-[17px]">{enabled ? "已启用" : "已暂停"}</span>
            <Switch checked={enabled} label="启用任务" disabled={blocked} change={setEnabled} />
          </div>}
          <div className={cn(card, !task.archivedAt && pausable ? "mt-3" : "mt-5")}>
            {!task.archivedAt && <Row day={formatTaskDay(task.dueAt, zone)} time={time(task.dueAt)} status={label} className={enabled ? undefined : "opacity-50"} />}
            {latest && <Row day={formatTaskDay(latest.scheduledAt, zone)} time={time(latest.scheduledAt) + (latest.trigger === "manual" ? " · 手动运行" : "")} status={runLabel(latest.state)}
              className={task.archivedAt ? undefined : divider} open={running ? undefined : () => setRun(latest)} />}
            <button type="button" className={cn("flex h-[54px] w-full items-center justify-between px-4 text-start text-[17px] active:bg-black/5 dark:active:bg-white/5", (!task.archivedAt || latest) && divider)}
              onClick={() => setShowingRuns(true)}>查看运行记录<ChevronRight aria-hidden="true" className={cn("size-[18px] shrink-0", secondary)} strokeWidth={1.75} /></button>
          </div>
          {task.text !== task.title && <div className={cn(card, "mt-3")}>
            <button type="button" aria-expanded={instruction} onClick={() => setInstruction((open) => !open)}
              className="flex h-[54px] w-full items-center justify-between px-4 text-start text-[17px]">
              完整内容<Glyph name="chevron.down" size={20} className={cn("transition-transform duration-[170ms]", secondary, instruction && "rotate-180")} />
            </button>
            {instruction && <p className={cn("px-4 pb-4 whitespace-pre-wrap wrap-anywhere", secondary)}>{task.text}</p>}
          </div>}
          {!task.archivedAt && <div className="sticky bottom-0 -mx-5 mt-5 flex flex-col gap-1.5 border-t border-black/10 bg-[#fcfcfc] px-5 pt-3 dark:bg-[#292929] dark:border-white/12">
            {actionError && <p role="alert" className="pb-1 text-center text-[13px] leading-[18px] text-[#d3303c] dark:text-[#ff6961]">{actionError}</p>}
            {edit && <button type="button" disabled={Boolean(readError)} onClick={() => edit(task)} className={cn(action, "bg-linear-to-r from-[#0063d3] to-[#4253e3] text-white")}>在聊天中编辑</button>}
            <button type="button" disabled={blocked || starting || running} onClick={runNow} className={cn(action, "bg-black/[0.06] dark:bg-white/10")}>
              {(starting || running) && <Spinner />}{running ? "正在运行" : "立即运行"}</button>
            <button type="button" disabled={blocked || removing} onClick={() => { clearRemoveError(); setConfirming(true); }}
              className={cn(action, "text-[#d3303c] dark:text-[#ff6961]")}>删除</button>
          </div>}
        </>}
      </>}
    </div>
    {showingRuns && <TaskRunsSheet name={name} zone={zone} history={history} more={more} loading={loadingMore} error={historyError} loadMore={loadMore}
      open={setRun} close={() => setShowingRuns(false)} />}
    {run && <TaskRunSheet key={run.id} run={run} zone={zone} close={() => setRun(undefined)} />}
    {confirming && <ConfirmSheet title="删除任务？" message={`删除后，“${name}”不会再运行。`} action="删除任务" pending={removing} error={removeError}
      close={() => setConfirming(false)} confirm={remove} testID="task-delete-confirm" />}
  </BottomSheet>;
}

/** iOS `TaskRuns`: a centred title that the list scrolls under, and one card of runs that reads on at its end. */
function TaskRunsSheet({ name, zone, history, more, loading, error, loadMore, open, close }: {
  name: string; zone?: string; history?: TaskRun[]; more: boolean; loading: boolean; error: string; loadMore: () => void; open: (run: TaskRun) => void; close: () => void;
}) {
  const end = useRef<HTMLDivElement>(null);
  const read = useRef(loadMore);
  read.current = loadMore;
  const count = history?.length ?? 0;
  useEffect(() => {
    const node = end.current;
    if (!node || !more || error) return;
    const observer = new IntersectionObserver((entries) => { if (entries.some((entry) => entry.isIntersecting)) read.current(); });
    observer.observe(node);
    return () => observer.disconnect();
  }, [more, error, count]);
  return <DetentSheet title="运行记录" description={`任务：${name}`} close={close} closeLabel="关闭运行记录" data-testid="task-runs-sheet"
    header={<div aria-hidden="true" className="pointer-events-none absolute inset-x-0 top-0 bg-linear-to-b from-[#fcfcfc] from-70% to-transparent px-16 pt-4 pb-[22px] text-center dark:from-[#1c1c1e]">
      <p className="text-[17px] leading-[22px] font-semibold">运行记录</p>
      <p className={cn("mt-0.5 truncate text-[15px] leading-5", secondary)}>任务：{name}</p>
    </div>}>
    <div className="px-4 pt-[75px] pb-[max(24px,env(safe-area-inset-bottom))]">
      {!history ? <Loading page />
        : count === 0 ? <p className={cn("pt-10 text-center", secondary)}>暂未运行</p>
        : <div className={card}>{history.map((run, index) => <Row key={run.id} day={formatTaskDay(run.scheduledAt, zone)} time={formatTaskTime(run.scheduledAt, zone, "time")}
          status={runLabel(run.state)} className={index ? divider : undefined} open={() => open(run)} />)}</div>}
      {error && <div className="flex flex-col items-center gap-2 pt-4"><Failure message={error} /><Button type="button" variant="glass" size="sm" onClick={loadMore}>重试</Button></div>}
      {more && !error && <div ref={end} className="flex min-h-11 items-center justify-center">{loading && <Loading inline />}</div>}
    </div>
  </DetentSheet>;
}

/** iOS `TaskRunResult`: how one run ended, when, and what it left. */
function TaskRunSheet({ run, zone, close }: { run: TaskRun; zone?: string; close: () => void }) {
  const [record, setRecord] = useState<ActivityRecord>();
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!run.workId) return;
    const controller = new AbortController();
    activityAPI.record(run.workId, controller.signal).then(setRecord, () => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [run.workId]);
  const reason = run.skipReason || run.executionReason;
  let result: ReactNode;
  if (record?.subtitle) result = <ReportMarkdown text={record.subtitle} className="text-[16px]" />;
  else if (reason) result = <p className="text-[17px] leading-6 wrap-anywhere">{formatState(reason)}</p>;
  else if (failed) result = <p className={secondary}>无法读取这次运行的结果。</p>;
  else if (run.workId && !record) result = <Loading page />;
  else result = <p className={secondary}>这次运行没有留下结果。</p>;
  const label = runLabel(run.state);
  return <DetentSheet title={label} description="运行结果" close={close} closeLabel="关闭运行结果" data-testid="task-run-sheet">
    <div className="flex flex-col px-5 pt-[29px] pb-[max(32px,env(safe-area-inset-bottom))]">
      <h2 className="pe-14 text-[17px] leading-[22px] font-semibold">{label}</h2>
      <time dateTime={run.finishedAt ?? run.startedAt ?? run.scheduledAt} className="mt-[26px] text-[13px] leading-[18px]">{formatTaskTime(run.finishedAt ?? run.startedAt ?? run.scheduledAt, zone)}</time>
      <div className="mt-[15px]">{result}</div>
    </div>
  </DetentSheet>;
}
