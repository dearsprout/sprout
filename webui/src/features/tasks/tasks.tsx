import { Calendar, Search } from "@/components/ui/icons";
import { useCallback, useEffect, useId, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api, newRequestID, streamTaskDirectoryUpdates } from "@/client/api";
import type { Task } from "@/client/api";
import { errorMessage, formatState, localZone } from "@/client/format";
import { ActivityGroups, mobileRow } from "@/features/activity/activity-list";
import { ScheduledMark } from "@/features/activity/marks";
import { useActivityFeed } from "@/features/activity/use-activity-feed";
import { Button } from "@/components/ui/button";
import { cardControl, cardOverlay, desktopCard } from "@/components/ui/desktop-card";
import { Glyph } from "@/components/ui/glyph";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger, sheetContentMotion, sheetOverlayMotion } from "@/components/ui/dialog";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { ActivitySkeleton, PanelCenteredEmpty } from "@/components/ui/panel-states";
import { useDetents } from "@/components/ui/use-detents";
import { cn } from "@/lib/utils";
import { TaskDetails } from "./task-details";
import { WatcherSection, useWatchers } from "./watchers";
import { cadenceLabel, formatTaskDay, formatTaskTime, scheduleInterval, taskTimeZone } from "./task-time";

type Schedule = "once" | "interval" | "cron";
type TaskSnapshot = { kind: "directory"; tasks: Task[]; revision: number };
const taskCadences = [
  { id: "once", label: "提醒" },
  { id: "daily", label: "每日" },
  { id: "weekly", label: "每周" },
  { id: "monthly", label: "每月" },
  { id: "yearly", label: "每年" },
  { id: "other", label: "其他" },
] as const;
type TaskCadence = (typeof taskCadences)[number]["id"];
// The assistant panel shows the last scheduled tasks at once when it reopens (iOS `ScheduledCache`).
const mobileTaskCache: { snapshot?: TaskSnapshot } = {};

export function Tasks({ sessionID, edit, mobile = false, paused = false }: {
  sessionID: string;
  edit?: (task: Task) => boolean | void;
  mobile?: boolean;
  paused?: boolean;
}) {
  const idPrefix = useId();
  const [snapshot, setSnapshot] = useState<TaskSnapshot | undefined>(() => mobile ? mobileTaskCache.snapshot : undefined);
  useEffect(() => {
    if (mobile && snapshot) mobileTaskCache.snapshot = snapshot;
  }, [mobile, snapshot]);
  const currentSnapshot = snapshot?.tasks;
  const tasks = currentSnapshot?.filter((task) => task.state === "scheduled" || task.state === "active");
  const [title, setTitle] = useState("");
  const [due, setDue] = useState(nextHour);
  const [mode, setMode] = useState<NonNullable<Task["mode"]>>("reminder");
  const [schedule, setSchedule] = useState<Schedule>("once");
  const [interval, setIntervalMinutes] = useState("60");
  const [cron, setCron] = useState("");
  const [timeZone, setTimeZone] = useState(localZone);
  const [pending, setPending] = useState("");
  const [reading, setReading] = useState(false);
  const [readError, setReadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [formOpen, setFormOpen] = useState(false);
  const [scheduledOpen, setScheduledOpen] = useState(true);
  const [directoryOpen, setDirectoryOpen] = useState(false);
  const [selectedTask, setSelectedTask] = useState<Task>();
  const listHeading = useRef<HTMLHeadingElement>(null);
  const openingTaskChat = useRef(false);
  const request = useRef<AbortController>(undefined);
  const directoryRevision = useRef(0);
  const retry = useRef<{ fingerprint: string; id: string } | null>(null);
  const followup = mode === "followup";

  const read = useCallback(async () => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setReading(true);
    const { signal } = controller;
    try {
      const next = await api.taskDirectory(signal);
      if (signal.aborted || next.revision < directoryRevision.current) return;
      directoryRevision.current = next.revision;
      setSnapshot({ kind: "directory", tasks: next.tasks.filter((task) => !task.archivedAt), revision: next.revision });
      setReadError("");
    } catch (failure) {
      if (!controller.signal.aborted) setReadError(errorMessage(failure));
    } finally {
      if (request.current === controller) {
        request.current = undefined;
        setReading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (paused) return;
    void read();
    return () => {
      request.current?.abort();
      request.current = undefined;
    };
  }, [read, paused]);

  useEffect(() => {
    if (paused) return;
    let scheduled: number | undefined;
    function readSoon() {
      if (scheduled === undefined) scheduled = window.setTimeout(() => {
        scheduled = undefined;
        void read();
      }, 80);
    }
    const close = streamTaskDirectoryUpdates(directoryRevision.current, (revision) => {
      if (revision > directoryRevision.current) readSoon();
    }, readSoon);
    window.addEventListener("online", readSoon);
    return () => {
      close();
      window.removeEventListener("online", readSoon);
      window.clearTimeout(scheduled);
    };
  }, [read, paused]);

  async function add(event: FormEvent) {
    event.preventDefault();
    if (!title.trim() || pending) return;
    setPending("create");
    setActionError("");
    try {
      const input = {
        sessionId: sessionID,
        text: title.trim(),
        mode: followup ? mode : undefined,
        dueAt: schedule === "cron" ? undefined : new Date(due).toISOString(),
        intervalSeconds: schedule === "interval" ? Number(interval) * 60 : undefined,
        cron: schedule === "cron" ? cron.trim() : undefined,
        timeZone: schedule === "cron" ? timeZone.trim() : undefined,
      };
      const fingerprint = JSON.stringify(input);
      if (retry.current?.fingerprint !== fingerprint) {
        retry.current = { fingerprint, id: newRequestID() };
      }
      await api.createTask({ ...input, id: retry.current.id });
      retry.current = null;
      setTitle("");
      setMode("reminder");
      setFormOpen(false);
      await read();
    } catch (failure) {
      setActionError(errorMessage(failure));
    } finally {
      setPending("");
    }
  }

  function retryTasks() {
    if (!paused && !request.current) void read();
  }

  // ACT-01: the activity threads of every chat, below the scheduled tasks.
  const feed = useActivityFeed({ enabled: true, paused });
  const historyEmpty = feed.activities?.length === 0 && !feed.error;
  const historyPending = !feed.activities && !feed.error;
  const watchers = useWatchers(paused);

  if (mobile && !actionError && !readError && (historyEmpty || historyPending)) {
    if (!tasks || historyPending) return <ActivitySkeleton />;
    if (tasks.length === 0 && !watchers.list?.length) return <PanelCenteredEmpty title="活动" detail="暂无活动" testID="sprout-profile-activity-empty" />;
  }

  return (
    <Dialog open={directoryOpen} onOpenChange={setDirectoryOpen}>
    <div className="flex min-w-0 flex-col gap-4 pb-6">
      {actionError && <div className="px-4"><Failure message={actionError} /></div>}
      {(!mobile || readError || (tasks && tasks.length > 0)) && <section aria-labelledby={`${idPrefix}-reminder-list-title`} className="min-w-0">
        {mobile ? <h3 ref={listHeading} tabIndex={-1} id={`${idPrefix}-reminder-list-title`} className="px-4 outline-none">
          <button type="button" aria-expanded={scheduledOpen} onClick={() => setScheduledOpen((open) => !open)}
            className="flex min-h-[30px] w-full items-center justify-between gap-2 text-start text-[17px] leading-[22px] font-semibold">
            {tasks ? `${tasks.length}项定时任务` : "定时任务"}
            <Glyph name="chevron.down" size={18} className={cn("text-[#00040996] transition-transform duration-[170ms] dark:text-[#adadad]", !scheduledOpen && "rotate-180")} />
          </button>
        </h3> : <div className="flex min-h-[38px] items-center justify-between gap-2 px-4 pt-2">
          <h3 ref={listHeading} tabIndex={-1} id={`${idPrefix}-reminder-list-title`}
            className="min-w-0 text-[16px] leading-[22px] font-medium">定时任务</h3>
          <Button type="button" variant="quiet" size="icon" className="size-7" title="添加提醒"
            aria-label="添加提醒" aria-expanded={formOpen} onClick={() => setFormOpen((open) => !open)}>
            <Glyph name="plus" size={18} />
          </Button>
        </div>}
        {!mobile && formOpen && (
          <form onSubmit={(event) => void add(event)} className="mx-4 mb-2 flex min-w-0 flex-col gap-3 rounded-[18px] border border-black/10 dark:border-white/14 bg-white dark:bg-[#262626] p-3">
            <FieldGroup className="gap-3">
              <Field>
                <FieldLabel htmlFor={`${idPrefix}-task-mode`}>任务类型</FieldLabel>
                <select
                  id={`${idPrefix}-task-mode`}
                  value={mode}
                  aria-describedby={followup ? `${idPrefix}-task-mode-description` : undefined}
                  onChange={(event) => setMode(event.target.value === "followup" ? "followup" : "reminder")}
                  className="h-9 w-full rounded-[12px] border border-black/10 dark:border-white/14 bg-white dark:bg-[#262626] px-2 text-sm outline-none focus-visible:ring-2 focus-visible:ring-sky-700 dark:focus-visible:ring-sky-400"
                >
                  <option value="reminder">发送提醒</option>
                  <option value="followup">检查并跟进</option>
                </select>
                {followup && <FieldDescription id={`${idPrefix}-task-mode-description`}>助理到时检查本会话，只有发现值得跟进的进展才发送消息。</FieldDescription>}
              </Field>
              <Field>
                <FieldLabel htmlFor={`${idPrefix}-task-title`}>{followup ? "检查什么" : "提醒内容"}</FieldLabel>
                <Input id={`${idPrefix}-task-title`} value={title} onChange={(event) => setTitle(event.target.value)} maxLength={2000}
                  placeholder={followup ? "例如，检查本周计划有没有新进展" : "例如，查看本周进度"} required />
              </Field>
              {schedule !== "cron" && <Field>
                <FieldLabel htmlFor={`${idPrefix}-task-due`}>{followup ? "首次检查时间" : "首次提醒时间"}</FieldLabel>
                <Input id={`${idPrefix}-task-due`} className="w-full min-w-0" type="datetime-local" value={due} onChange={(event) => setDue(event.target.value)} required />
              </Field>}
              <Field>
                <FieldLabel htmlFor={`${idPrefix}-task-schedule`}>重复方式</FieldLabel>
                <select
                  id={`${idPrefix}-task-schedule`}
                  value={schedule}
                  onChange={(event) => setSchedule(event.target.value as Schedule)}
                  className="h-9 w-full rounded-[12px] border border-black/10 dark:border-white/14 bg-white dark:bg-[#262626] px-2 text-sm outline-none focus-visible:ring-2 focus-visible:ring-sky-700 dark:focus-visible:ring-sky-400"
                >
                  <option value="once">只执行一次</option>
                  <option value="interval">按固定间隔</option>
                  <option value="cron">按 Cron 表达式</option>
                </select>
              </Field>
              {schedule === "interval" && (
                <Field>
                  <FieldLabel htmlFor={`${idPrefix}-task-interval`}>间隔分钟数</FieldLabel>
                  <Input id={`${idPrefix}-task-interval`} type="number" min={1} max={525600} value={interval} onChange={(event) => setIntervalMinutes(event.target.value)} required />
                </Field>
              )}
              {schedule === "cron" && (
                <>
                  <Field>
                    <FieldLabel htmlFor={`${idPrefix}-task-cron`}>Cron 表达式</FieldLabel>
                    <Input id={`${idPrefix}-task-cron`} value={cron} onChange={(event) => setCron(event.target.value)} placeholder="0 9 * * 1-5" required />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor={`${idPrefix}-task-zone`}>时区</FieldLabel>
                    <Input id={`${idPrefix}-task-zone`} value={timeZone} onChange={(event) => setTimeZone(event.target.value)} placeholder={localZone} required />
                  </Field>
                </>
              )}
            </FieldGroup>
            <Button type="submit" size="sm" className="self-start rounded-full" disabled={Boolean(pending) || !title.trim()}>
              {pending === "create" ? "添加中" : followup ? "创建跟进" : "创建提醒"}
            </Button>
          </form>
        )}
        {!paused && readError && <div className={cn("mb-2 flex flex-col items-start gap-2 px-4", mobile && "mt-2")}>
          <Failure message={readError} />
          <Button type="button" variant="glass" size="sm" disabled={reading} onClick={retryTasks}>
            {reading ? "正在读取任务" : "重试读取任务"}
          </Button>
        </div>}
        {(!mobile || scheduledOpen) && <>{!tasks ? !paused && !readError && <Loading /> : tasks.length === 0 ? !readError && (
          <p className="px-4 py-2 text-[13px] leading-[18px] text-[#00040996] dark:text-[#adadad]">{mobile ? "暂无定时任务" : "还没有定时任务。"}</p>
        ) : (
          <TaskRows tasks={tasks.slice(0, 3)} mobile={mobile} select={setSelectedTask} />
        )}
        {tasks && tasks.length > 0 && <DialogTrigger asChild>
          <Button type="button" variant="quiet" className={cn("mx-2 h-11 w-[calc(100%-16px)] px-2 text-[#111112] dark:text-[#f4f4f4]", mobile && "text-[15px] font-semibold")}>
            全部定时任务
          </Button>
        </DialogTrigger>}</>}
      </section>}
      <TaskDirectory close={() => setDirectoryOpen(false)} tasks={tasks} reading={reading} readError={readError} paused={paused} mobile={mobile}
        retry={retryTasks} select={setSelectedTask} returnFocus={(event) => {
          if (openingTaskChat.current) {
            event.preventDefault();
            openingTaskChat.current = false;
          } else if (!tasks?.length && listHeading.current?.isConnected) {
            event.preventDefault();
            listHeading.current.focus({ preventScroll: true });
          }
        }} />
      {selectedTask && <TaskDetails key={JSON.stringify([selectedTask.sessionId, selectedTask.id])}
        sessionID={selectedTask.sessionId} id={selectedTask.id} title={selectedTask.title}
        directoryRevision={snapshot?.kind === "directory" ? snapshot.revision : undefined}
        close={() => setSelectedTask(undefined)} changed={() => { void read(); }}
        edit={edit ? (task) => {
          if (edit(task) === false) return false;
          openingTaskChat.current = directoryOpen;
          setSelectedTask(undefined);
          setDirectoryOpen(false);
          return true;
        } : undefined} />}
      <WatcherSection watchers={watchers} mobile={mobile} />
      <ActivityGroups feed={feed} mobile={mobile} />
    </div>
    </Dialog>
  );
}

function scheduleCadence(task: Task): TaskCadence {
  const cron = task.cron?.trim();
  if (!cron) return (task.intervalSeconds ?? 0) > 0 ? "daily" : "once";
  const fields = cron.split(/\s+/u);
  if (fields.length !== 5) return "other";
  const unrestricted = (field: string) => /^(?:\*|\?)(?:\/1)?$/u.test(field);
  const monthDay = !unrestricted(fields[2]);
  const month = !unrestricted(fields[3]);
  const weekday = !unrestricted(fields[4]);
  if (!monthDay && !month && !weekday) return "daily";
  if (monthDay && !weekday) return month ? "yearly" : "monthly";
  if (weekday && !monthDay && !month) return "weekly";
  return "other";
}

/** “今天 10:23”, “明天 08:00”, otherwise the short date and time, in the task's own zone. */
function dayTime(task: Task): string {
  if (!task.dueAt) return "";
  const date = new Date(task.dueAt);
  if (Number.isNaN(date.getTime())) return "";
  const { zone, labelled } = taskTimeZone(task.timeZone);
  const day = (value: Date) => new Intl.DateTimeFormat("en-CA", { timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit" }).format(value);
  const today = day(new Date());
  const tomorrow = day(new Date(Date.now() + 86_400_000));
  const time = new Intl.DateTimeFormat("zh-CN", { timeStyle: "short", timeZone: zone }).format(date);
  const prefix = day(date) === today ? "今天" : day(date) === tomorrow ? "明天" : undefined;
  if (!prefix) return formatTaskTime(task.dueAt, task.timeZone);
  return labelled ? `${prefix} ${time}（${zone}）` : `${prefix} ${time}`;
}

function scheduleTime(task: Task, cadence?: TaskCadence): string {
  return formatTaskTime(task.dueAt, task.timeZone, cadence === "daily" ? "time" : "dateTime");
}

/** iOS `ScheduledTaskGroup.time`: how often an interval runs, the time of a daily task, otherwise the day and time. */
function mobileTime(task: Task, cadence?: TaskCadence) {
  const time = formatTaskTime(task.dueAt, task.timeZone, "time");
  if (!cadence) return time;
  return scheduleInterval(task) ?? (cadence === "daily" ? time : `${formatTaskDay(task.dueAt, task.timeZone)} ${time}`);
}

function TaskRows({ tasks, select, cadence, mobile = false }: { tasks: Task[]; select: (task: Task) => void; cadence?: TaskCadence; mobile?: boolean }) {
  if (mobile) return <ul className="flex flex-col">
    {tasks.map((task) => <li key={JSON.stringify([task.sessionId, task.id])}>
      <button type="button" className={mobileRow} onClick={() => select(task)}>
        <ScheduledMark />
        <span className="flex min-w-0 flex-1 flex-col gap-[3px]">
          <span className="line-clamp-2 text-[17px] leading-[22px] font-medium wrap-anywhere">{task.title}</span>
          <time dateTime={task.dueAt} className="text-[13px] leading-[18px] text-[#9a9c9f] dark:text-[#7c7c80]">{mobileTime(task, cadence)}</time>
        </span>
      </button>
    </li>)}
  </ul>;
  return <ul className="flex flex-col gap-px px-2">
    {tasks.map((task) => (
      <li key={JSON.stringify([task.sessionId, task.id])} className="relative flex min-h-14 min-w-0 items-start gap-2 rounded-[10px] p-2 hover:bg-[#f3f4f5] dark:hover:bg-[#2c2c2e]">
        <span className="grid size-10 shrink-0 place-items-center rounded-[10px] bg-[#f3f4f5] text-[#00040996] dark:bg-[#2c2c2e] dark:text-[#adadad]">
          {task.mode === "followup" ? <Search aria-hidden="true" className="size-[18px]" strokeWidth={1.65} /> : <Calendar aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />}
        </span>
        <div className="min-w-0 flex-1">
          <button type="button" className="line-clamp-2 block max-w-full text-start text-[14px] leading-5 font-medium wrap-anywhere text-[#111112] outline-none after:absolute after:inset-0 after:rounded-[10px] focus-visible:after:ring-2 focus-visible:after:ring-sky-700 dark:text-[#f4f4f4]" onClick={() => select(task)}>
            {task.title}
          </button>
          <p className="text-[13px] leading-5 wrap-anywhere text-[#686a6d] dark:text-[#adadad]">
            {task.mode === "followup" && "跟进 · "}
            {cadence ? scheduleInterval(task) ?? <time dateTime={task.dueAt}>{scheduleTime(task, cadence)}</time> : <>
              <time dateTime={task.dueAt}>{dayTime(task)}</time>
              {` · ${cadenceLabel(task) ?? formatState(task.state)}`}
            </>}
          </p>
          {task.runState && <p className="text-xs leading-4 text-muted-foreground">最近检查 · {formatState(task.runState)}</p>}
        </div>
      </li>
    ))}
  </ul>;
}

function TaskDirectory({ tasks, reading, readError, paused, mobile, retry, select, close, returnFocus }: {
  tasks?: Task[]; reading: boolean; readError: string; paused: boolean; mobile: boolean;
  retry: () => void; select: (task: Task) => void; close: () => void; returnFocus: (event: Event) => void;
}) {
  const label = useId();
  // The desktop splits the list only by whether a task still runs; the phone by how often.
  const waiting = [...tasks ?? []].sort((left, right) => Date.parse(left.dueAt) - Date.parse(right.dueAt));
  const states = [
    { label: "近期", rows: waiting.filter((task) => task.state !== "paused") },
    { label: "已暂停", rows: waiting.filter((task) => task.state === "paused") },
  ];
  const groups = new Map<TaskCadence, Task[]>();
  for (const task of tasks ?? []) {
    const cadence = scheduleCadence(task);
    const group = groups.get(cadence);
    if (group) group.push(task);
    else groups.set(cadence, [task]);
  }
  const [sheet, setSheet] = useState<HTMLDivElement | null>(null);
  const detents = useDetents(mobile ? sheet : null, { rest: 0.52, grows: true, locked: false, close });
  return <DialogContent ref={setSheet} showCloseButton={false} onCloseAutoFocus={returnFocus} motion={!mobile} style={mobile ? detents.style : undefined}
    overlayProps={mobile ? { className: cn("bg-black/20 dark:bg-black/45", sheetOverlayMotion) } : cardOverlay}
    className={cn("flex min-w-0 flex-col gap-0 overflow-hidden bg-[#f8f8f8] p-0 dark:bg-[#171717]",
      mobile ? cn(detents.className, sheetContentMotion) : cn(desktopCard, "max-h-[min(85dvh,760px)] max-w-[512px]"))}>
    <DialogHeader className={cn("flex-row items-center justify-between gap-3 px-4 pb-2", mobile ? "pt-[var(--bar-inset)]" : "ps-6 pt-4 pb-3")}>
      <DialogTitle className={cn("m-0 pr-0", mobile ? "text-[22px] leading-tight" : "text-[18px] leading-[26px] font-semibold")}>定时任务</DialogTitle>
      <DialogDescription className="sr-only">查看当前可读取的定时任务</DialogDescription>
      <DialogClose asChild>
        {mobile ? <Button type="button" variant="glass" size="icon-lg" aria-label="关闭定时任务" className="shrink-0 rounded-full"><Glyph name="close" size={24} /></Button>
          : <button type="button" aria-label="关闭定时任务" title="关闭定时任务" className={cardControl}><Glyph name="close" size={20} /></button>}
      </DialogClose>
    </DialogHeader>
    <div onScroll={(event) => detents.scrolled(event.currentTarget.scrollTop)} className="min-h-0 flex-1 overflow-y-auto overscroll-contain pt-1 pb-[max(16px,env(safe-area-inset-bottom))]">
      {readError && <div className="flex flex-col items-start gap-2 px-4 py-2">
        <Failure message={readError} />
        <Button type="button" variant="glass" size="sm" disabled={reading || paused} onClick={retry}>
          {reading ? "正在读取任务" : "重试读取任务"}
        </Button>
      </div>}
      {!tasks && !readError && (paused ? <p className="px-4 py-2 text-sm text-muted-foreground">连接恢复后可查看定时任务。</p> : <Loading page />)}
      {tasks?.length === 0 && !readError && <p className="px-4 py-2 text-sm text-muted-foreground">还没有定时任务。</p>}
      {!mobile && states.map(({ label: heading, rows }, index) => rows.length > 0 && <section key={heading} aria-labelledby={`${label}-${index}`} className="px-2 pb-2">
        <h3 id={`${label}-${index}`} className="px-4 py-1.5 text-[13px] leading-[18px] font-medium text-[#686a6d] dark:text-[#adadad]">{heading}</h3>
        <TaskRows tasks={rows} select={select} />
      </section>)}
      {mobile && taskCadences.map(({ id, label: heading }) => {
        const rows = groups.get(id);
        return rows && <section key={id} aria-labelledby={`${label}-${id}`}>
          <h3 id={`${label}-${id}`} className="px-4 pt-3 text-[17px] font-semibold">{heading}</h3>
          <TaskRows tasks={rows} cadence={id} mobile select={select} />
        </section>;
      })}
    </div>
  </DialogContent>;
}

function nextHour() {
  const date = new Date(Date.now() + 60 * 60 * 1000);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
}
