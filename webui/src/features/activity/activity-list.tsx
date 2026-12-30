import { ChevronRight, ChevronUp, CircleCheck, CircleX } from "@/components/ui/icons";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { Button } from "@/components/ui/button";
import { DetentSheet } from "@/components/ui/detent-sheet";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { Glyph } from "@/components/ui/glyph";
import { InlineMarkdown } from "@/components/ui/inline-markdown";
import { cardControl, cardOverlay, desktopCard } from "@/components/ui/desktop-card";
import { cn } from "@/lib/utils";
import { activityAPI, currentSteps, elapsedText, isRunning, mergeActions, refreshRequired } from "./activity-api";
import type { ActivityAction, ActivityCurrent, ActivityRecord, ActivitySection } from "./activity-api";
import { chatSource } from "./chat-source";
import { ActivityMark, WorkingMark } from "./marks";
import { loadMarkdown, ReportMarkdown } from "./report-markdown";
import type { ActivityFeed } from "./use-activity-feed";

function dayKey(value: string) {
  const date = new Date(value);
  return new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();
}

function dayLabel(key: number) {
  const today = dayKey(new Date().toISOString());
  if (key === today) return "今天";
  if (key === today - 86_400_000) return "昨天";
  return new Date(key).toLocaleDateString("zh-CN", { month: "long", day: "numeric" });
}

const timeFormat = new Intl.DateTimeFormat("zh-CN", { hour: "numeric", minute: "2-digit" });

/** The row summary: the live action while running, otherwise the thread's subtitle. */
function rowSummary(record: ActivityRecord) {
  return isRunning(record) ? record.statusTitle || record.subtitle : record.subtitle;
}

function failed(record: ActivityRecord) {
  return record.details.thread.finishStatus === "failed";
}

/** Activity threads grouped by local day, newest first. */
export function ActivityGroups({ feed, mobile }: { feed: ActivityFeed; mobile: boolean }) {
  const [selected, setSelected] = useState<string>();
  const [closed, setClosed] = useState<Set<number>>(() => new Set());
  const sentinel = useRef<HTMLDivElement>(null);
  const groups = useMemo(() => {
    const byDay = new Map<number, ActivityRecord[]>();
    for (const record of feed.activities ?? []) {
      const key = dayKey(record.createdAt);
      byDay.set(key, [...(byDay.get(key) ?? []), record]);
    }
    return [...byDay.entries()].sort((a, b) => b[0] - a[0]);
  }, [feed.activities]);
  const { hasMore, loadingMore, moreError, loadMore } = feed;

  useEffect(() => {
    const node = sentinel.current;
    if (!node || !hasMore || moreError) return;
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting) && !loadingMore) void loadMore();
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [hasMore, loadingMore, moreError, loadMore]);

  if (feed.error && !feed.activities) {
    // 活动加载失败 is centred with a plain 重试; it does not retry by itself.
    return <div role="status" className="flex flex-col items-center gap-6 px-4 py-[120px] text-center" data-testid="activity-error">
      <p className="text-[17px]">活动加载失败</p>
      <button type="button" className="text-[15px] font-semibold" onClick={feed.retry}>重试</button>
    </div>;
  }
  if (!feed.activities) return <Loading page />;

  return <section aria-label="活动" className={cn("min-w-0", mobile && "flex flex-col gap-[19px]")} data-testid="activity-groups">
    {feed.error && <div className="flex items-center gap-2 px-4 pb-2">
      <Failure message={feed.error} />
      <Button type="button" variant="glass" size="sm" onClick={feed.retry}>重试</Button>
    </div>}
    {groups.length === 0 && !mobile && <p className="px-4 py-2 text-[13px] leading-[18px] text-[#00040996] dark:text-[#adadad]">还没有活动。</p>}
    {groups.map(([key, records]) => {
      const open = !closed.has(key);
      return <div key={key} className="min-w-0">
        <button type="button" aria-expanded={open}
          onClick={() => setClosed((previous) => {
            const next = new Set(previous);
            if (!next.delete(key)) next.add(key);
            return next;
          })}
          className={cn("mx-4 flex w-[calc(100%-32px)] items-center justify-between gap-2 text-start leading-[22px]", mobile ? "min-h-[30px] text-[17px] font-semibold" : "min-h-[34px] text-[16px] font-medium")}>
          {dayLabel(key)}
          <Glyph name="chevron.down" size={18} className={cn("text-[#00040996] transition-transform duration-[170ms] dark:text-[#adadad]", !open && "rotate-180")} />
        </button>
        {open && <ul className={mobile ? "flex flex-col" : "flex flex-col gap-px px-2"}>
          {records.map((record) => (
            <li key={record.id}>
              <button type="button" data-testid={`activity-row-${record.id}`} onClick={() => setSelected(record.id)}
                className={mobile ? mobileRow : "flex min-h-14 w-full min-w-0 items-start gap-2 rounded-[10px] p-2 text-start hover:bg-[#f3f4f5] dark:hover:bg-[#2c2c2e]"}>
                {mobile ? <ActivityMark /> : <span className="grid size-10 shrink-0 place-items-center rounded-[10px] bg-[#f3f4f5] text-[#00040996] dark:bg-[#2c2c2e] dark:text-[#adadad]">
                  {isRunning(record) ? <Spinner /> : failed(record) ? <CircleX aria-hidden="true" className="size-[18px]" strokeWidth={1.65} /> : <CircleCheck aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />}
                </span>}
                <span className={cn("min-w-0 flex-1", mobile && "flex flex-col gap-[3px]")}>
                  <span className="flex items-center gap-1.5">
                    <span className={cn("line-clamp-2 font-medium wrap-anywhere", mobile ? "text-[17px] leading-[22px]" : "text-[14px] leading-5")}>{record.title}</span>
                    {failed(record) && <span aria-label="未完成" className="size-1.5 shrink-0 rounded-full bg-[#e5484d]" />}
                  </span>
                  {rowSummary(record) && <span className={cn("line-clamp-2 leading-5 wrap-anywhere text-[#686a6d] dark:text-[#adadad]", mobile ? "text-[15px]" : "text-[13px]")}>{rowSummary(record)}</span>}
                  <span className={mobile ? "block truncate text-[13px] leading-[18px] text-[#9a9c9f] dark:text-[#7c7c80]" : "block truncate text-[12px] leading-[18px] text-[#686a6d] dark:text-[#adadad]"}>{timeFormat.format(new Date(record.createdAt))} · {chatSource(record.sessionKind, record.sessionTitle)}</span>
                </span>
              </button>
            </li>
          ))}
        </ul>}
      </div>;
    })}
    {hasMore && <div ref={sentinel} className="flex min-h-10 items-center justify-center px-4">
      {moreError ? <Button type="button" variant="glass" size="sm" onClick={() => void loadMore()}>重试加载更早活动</Button>
        : loadingMore ? <Loading inline /> : null}
    </div>}
    {selected && <ActivityDetail key={selected} feed={feed} id={selected} mobile={mobile} close={() => setSelected(undefined)} />}
  </section>;
}

/** iOS `historyRow`: a 44 px mark, the title and the lines under it, 15 px below the row before it. */
export const mobileRow = "flex min-h-[83px] w-full min-w-0 items-start gap-2.5 px-4 pt-[15px] text-start active:opacity-60";

function Spinner({ className }: { className?: string }) {
  return <span aria-hidden="true" className={cn("size-[15px] rounded-full border-[1.6px] border-current border-t-transparent motion-safe:animate-spin", className)} />;
}

const tagStyles: Record<string, { label: string; className: string }> = {
  running: { label: "进行中", className: "bg-[#111113] text-white dark:bg-white dark:text-[#111113]" },
  success: { label: "已完成", className: "bg-[#eaf4eb] text-[#3f8f3e] dark:bg-[#1f3a22] dark:text-[#8fd18c]" },
  failed: { label: "未完成", className: "bg-[#fdeceb] text-[#c2362f] dark:bg-[#43201e] dark:text-[#ff9b92]" },
  cancelled: { label: "已停止", className: "bg-[#ececec] text-[#555] dark:bg-[#333] dark:text-[#c8c8c8]" },
};

function statusTag(record: ActivityRecord) {
  if (isRunning(record)) return tagStyles.running;
  return tagStyles[record.details.thread.finishStatus ?? ""] ?? tagStyles.success;
}

type Steps = { actions: ActivityAction[]; cursor?: string; baseSeq: number; loading: boolean; error: string };
type Report = { action: ActivityAction; text: string; next?: string; baseSeq?: number; loading: boolean; error: string };

/** The task card: status, title, summary and the step timeline; a step opens its report: a pushed page on phones, beside the steps on the desktop. */
function ActivityDetail({ feed, id, mobile, close }: {
  feed: ActivityFeed; id: string; mobile: boolean; close: () => void;
}) {
  const record = feed.activities?.find((item) => item.id === id);
  // Its chat was deleted, and the thread with it.
  const known = useRef(false);
  useEffect(() => {
    if (record) known.current = true;
    else if (known.current) close();
  }, [record, close]);
  const [steps, setSteps] = useState<Steps>({ actions: [], baseSeq: 0, loading: true, error: "" });
  const [report, setReport] = useState<Report>();
  const controller = useRef(new AbortController());
  const latestSeq = useRef(0);
  const reportRef = useRef<Report>(undefined);
  reportRef.current = report;
  useEffect(() => {
    // Reports are Markdown: fetch the renderer with the card so a step never shows raw syntax first.
    void loadMarkdown();
    const current = controller.current;
    return () => current.abort();
  }, []);

  const loadFirst = useCallback(async () => {
    setSteps((previous) => ({ ...previous, loading: true, error: "" }));
    try {
      const page = await activityAPI.actions(id, {}, controller.current.signal);
      // A newer frame may arrive while the initial page is in flight.
      if (page.actionsBaseSeq < latestSeq.current) {
        void loadFirst();
        return;
      }
      latestSeq.current = page.actionsBaseSeq;
      setSteps({ actions: mergeActions([], page.actions), cursor: page.nextCursor, baseSeq: page.actionsBaseSeq, loading: false, error: "" });
    } catch {
      if (controller.current.signal.aborted) return;
      setSteps((previous) => ({ ...previous, loading: false, error: "暂时无法读取步骤。" }));
    }
  }, [id]);

  const loadReport = useCallback(async (action: ActivityAction, cursor?: string, baseSeq?: number) => {
    setReport((previous) => ({ action, text: previous?.action.id === action.id ? previous.text : "", next: cursor ? previous?.next : undefined,
      baseSeq, loading: true, error: "" }));
    try {
      const page = await activityAPI.report(id, action.id, { cursor, baseSeq }, controller.current.signal);
      setReport((previous) => previous?.action.id !== action.id ? previous : {
        action: page.action, text: (cursor ? previous.text : "") + page.report, next: page.nextCursor,
        baseSeq: page.actionsBaseSeq, loading: false, error: "",
      });
    } catch (failure) {
      if (controller.current.signal.aborted) return;
      if (refreshRequired(failure) && cursor) {
        // The step changed between pages: read the whole report again rather than splicing two versions.
        void loadReport(action);
        return;
      }
      setReport((previous) => previous?.action.id !== action.id ? previous : { ...previous, loading: false, error: "暂时无法读取步骤详情。" });
    }
  }, [id]);

  useEffect(() => { void loadFirst(); }, [loadFirst]);

  useEffect(() => feed.observe(id, (signal) => {
    if (signal.kind === "refresh") {
      void loadFirst();
      const open = reportRef.current;
      if (open) void loadReport(open.action);
      return;
    }
    const update = signal.update;
    if (update.seq <= latestSeq.current) return;
    latestSeq.current = update.seq;
    setSteps((previous) => ({
      ...previous, baseSeq: update.seq,
      actions: mergeActions(previous.actions, update.actionsUpdate, update.actionsRemoved),
    }));
    const open = reportRef.current;
    if (open && update.actionsRemoved.includes(open.action.id)) setReport(undefined);
    const changed = open && update.actionsUpdate.find((action) => action.id === open.action.id);
    if (changed) void loadReport(changed);
  }), [feed, id, loadFirst, loadReport]);

  async function loadOlder() {
    if (!steps.cursor || steps.loading) return;
    setSteps((previous) => ({ ...previous, loading: true, error: "" }));
    try {
      const page = await activityAPI.actions(id, { cursor: steps.cursor, baseSeq: steps.baseSeq }, controller.current.signal);
      if (page.actionsBaseSeq < latestSeq.current) {
        void loadFirst();
        return;
      }
      setSteps((previous) => ({ ...previous, actions: mergeActions(previous.actions, page.actions), cursor: page.nextCursor,
        loading: false }));
    } catch (failure) {
      if (controller.current.signal.aborted) return;
      if (refreshRequired(failure)) {
        // The steps changed between pages: start again from the newest page.
        void loadFirst();
        return;
      }
      setSteps((previous) => ({ ...previous, loading: false, error: "暂时无法读取更早的步骤。" }));
    }
  }

  const reportPage = report && <div className={cn("flex min-w-0 flex-col", mobile ? "gap-3.5 px-6 pt-[66px] pb-[max(32px,env(safe-area-inset-bottom))]" : "gap-3 px-8 pt-6 pb-10")} data-testid="activity-report">
    <h2 className="text-[17px] leading-6 font-semibold wrap-anywhere">{report.action.title}</h2>
    {!mobile && report.action.subtitle && <p className="-mt-1 text-[14px] leading-5 wrap-anywhere text-[#686a6d] dark:text-[#adadad]">{report.action.subtitle}</p>}
    {report.text && <ReportMarkdown text={report.text} className={mobile ? "text-[16px]" : undefined} />}
    {report.loading && !report.text && <Loading page />}
    {report.error && <div className="flex flex-col items-start gap-2">
      <Failure message={report.error} />
      <Button type="button" variant="glass" size="sm" onClick={() => void loadReport(report.action)}>重试</Button>
    </div>}
    {!report.error && report.next !== undefined && (
      <Button type="button" variant="glass" size="sm" className="self-start" data-testid="activity-report-more" disabled={report.loading}
        onClick={() => void loadReport(report.action, report.next, report.baseSeq)}>{report.loading ? "正在读取" : "继续读取"}</Button>
    )}
  </div>;
  // The timeline shows the running step with its time, so the summary says what the task is about.
  const summary = record && (record.details.sections.some((section) => section.current) ? record.subtitle : rowSummary(record));
  if (!mobile) return <DesktopDetail record={record} summary={summary} steps={steps} report={report?.action.id} page={reportPage} close={close}
    open={(action) => void loadReport(action)} overview={() => setReport(undefined)} older={() => void loadOlder()} retry={() => void loadFirst()} />;
  const card = !record ? <Loading page />
    : <div className="flex min-w-0 flex-col px-5 pt-6 pb-[max(32px,env(safe-area-inset-bottom))]">
      <span className={cn("self-start rounded-[6px] px-2.5 text-[13px] leading-7 font-semibold", statusTag(record).className)}
        data-testid="activity-status">{statusTag(record).label}</span>
      <h2 className="mt-3 pe-12 text-[17px] leading-[22px] font-semibold wrap-anywhere">{record.title}</h2>
      {summary && <p className="mt-2.5 text-[15px] leading-5 wrap-anywhere">{summary}</p>}
      <p className="mt-2 text-[13px] leading-[18px] text-[#00040996] dark:text-[#adadad]">{timeFormat.format(new Date(record.createdAt))} · {chatSource(record.sessionKind, record.sessionTitle)}</p>
      {!isRunning(record) && record.details.thread.finishMessage && <p className="mt-4 text-[15px] leading-[22px] wrap-anywhere">
        <InlineMarkdown text={record.details.thread.finishMessage} />
      </p>}
      <Timeline sections={record.details.sections} steps={steps} running={isRunning(record)} open={(action) => void loadReport(action)}
        older={() => void loadOlder()} retry={() => void loadFirst()} />
    </div>;

  return <DetentSheet title={record?.title ?? "活动"} description="活动详情" close={close} closeLabel="关闭任务详情" data-testid="activity-detail"
    page={reportPage} back={{ label: "返回步骤", onClick: () => setReport(undefined) }}>{card}</DetentSheet>;
}

/**
 * The desktop's activity detail: most of the window, the status and title over a line, then the steps beside
 * what the chosen step did. Before a step is chosen, the right side tells how the whole task went.
 */
function DesktopDetail({ record, summary, steps, report, page, close, open, overview, older, retry }: {
  record?: ActivityRecord; summary?: string; steps: Steps; report?: string; page?: ReactNode; close: () => void;
  open: (action: ActivityAction) => void; overview: () => void; older: () => void; retry: () => void;
}) {
  const right = useRef<HTMLDivElement>(null);
  useEffect(() => { right.current?.scrollTo({ top: 0 }); }, [report]);
  return <Dialog open onOpenChange={(next) => { if (!next) close(); }}>
    <DialogContent showCloseButton={false} overlayProps={cardOverlay} data-testid="activity-detail" className={cn(desktopCard, "h-[calc(100dvh-4rem)] max-h-none w-[calc(100%-4rem)] max-w-[1440px]")}>
      <DialogDescription className="sr-only">活动详情</DialogDescription>
      {!record ? <><DialogTitle className="sr-only">活动</DialogTitle><Loading page /></> : <>
        <header className="flex shrink-0 items-start gap-4 border-b border-black/10 ps-8 pe-5 pt-6 pb-5 dark:border-white/12">
          <div className="flex min-w-0 flex-1 flex-col items-start gap-2">
            <span data-testid="activity-status" className={cn("rounded-[6px] px-2.5 py-0.5 text-[12px] leading-[18px] font-semibold", statusTag(record).className)}>{statusTag(record).label}</span>
            <DialogTitle className="line-clamp-2 text-[20px] leading-7 font-semibold wrap-anywhere">{record.title}</DialogTitle>
          </div>
          <DialogClose aria-label="关闭" title="关闭" className={cardControl}><Glyph name="close" size={20} /></DialogClose>
        </header>
        <div className="flex min-h-0 flex-1">
          <nav aria-label="步骤" className="w-[38%] max-w-[420px] min-w-[260px] shrink-0 overflow-y-auto overscroll-contain border-e border-black/10 px-5 py-4 dark:border-white/12">
            <button type="button" aria-current={report ? undefined : "true"} onClick={overview}
              className="-mx-2 mb-1 flex h-9 w-[calc(100%+16px)] items-center rounded-[10px] px-2 text-start text-[14px] font-medium outline-none hover:bg-black/[0.03] focus-visible:ring-2 focus-visible:ring-sky-700 aria-[current]:bg-[#f3f4f5] dark:hover:bg-white/5 dark:aria-[current]:bg-white/8">概要</button>
            <Timeline desktop selected={report} sections={record.details.sections} steps={steps} running={isRunning(record)} open={open} older={older} retry={retry} />
          </nav>
          <div ref={right} className="min-w-0 flex-1 overflow-y-auto overscroll-contain">
            <div className="mx-auto w-full max-w-[800px]">{page ?? <div data-testid="activity-overview" className="flex flex-col gap-3 px-8 pt-6 pb-10 text-[15px] leading-6">
              {summary && <p className="wrap-anywhere">{summary}</p>}
              {!isRunning(record) && record.details.thread.finishMessage && <p className="wrap-anywhere"><InlineMarkdown text={record.details.thread.finishMessage} /></p>}
              <time dateTime={record.createdAt} className="text-[13px] leading-[18px] text-[#686a6d] dark:text-[#adadad]">{dayLabel(dayKey(record.createdAt))} {timeFormat.format(new Date(record.createdAt))} · {chatSource(record.sessionKind, record.sessionTitle)}</time>
            </div>}</div>
          </div>
        </div>
      </>}
    </DialogContent>
  </Dialog>;
}

export function Timeline({ desktop = false, selected, sections, steps, running, open, older, retry }: {
  /** Beside the step's report, which `selected` names. */
  desktop?: boolean; selected?: string;
  sections: ActivitySection[]; steps: Steps; running: boolean; open: (action: ActivityAction) => void; older: () => void; retry: () => void;
}) {
  const ordered = [...sections].sort((a, b) => a.sectionOrder - b.sectionOrder);
  const currents = running ? currentSteps(sections, steps.actions) : new Map<string, ActivityCurrent>();
  const groups = ordered.map((section) => ({
    section,
    actions: steps.actions.filter((action) => action.sectionKey === section.sectionKey),
    current: currents.get(section.sectionKey),
  })).filter((group) => group.actions.length > 0 || group.current);
  return <div className={cn("flex min-w-0 flex-col gap-[21px]", desktop ? "pt-3" : "-mx-5 mt-4 border-t border-black/10 px-5 pt-[17px] dark:border-white/15")} data-testid="activity-timeline">
    {steps.cursor && <button type="button" disabled={steps.loading} onClick={older} data-testid="activity-steps-older"
      className="-my-2 flex items-center gap-2.5 self-start rounded-md py-2 text-[13px] leading-[18px] font-semibold text-[#5b5d60] transition-opacity duration-150 hover:text-[#111112] active:opacity-50 dark:text-[#a8a8a8] dark:hover:text-white">
      <span aria-hidden="true" className="flex size-[19px] shrink-0 items-center justify-center">{steps.loading ? <WorkingMark /> : <ChevronUp strokeWidth={1.75} className="size-[17px]" />}</span>
      {steps.loading ? "正在加载" : "加载更早的步骤"}</button>}
    {groups.map(({ section, actions, current }, groupIndex) => (
      <div key={section.sectionKey} className={cn("min-w-0", groupIndex > 0 && "border-t border-black/10 pt-[21px] dark:border-white/15")}>
        <h3 className="text-[13px] leading-4 font-semibold tabular-nums wrap-anywhere text-[#090909] dark:text-[#f4f4f4]">{section.sectionTitle}</h3>
        <ol className="mt-3.5 flex min-w-0 flex-col">
          {actions.map((action, index) => (
            <li key={action.id} className="relative isolate min-w-0 motion-safe:transition-[opacity,translate] motion-safe:duration-300 motion-safe:ease-out motion-safe:starting:translate-y-2 motion-safe:starting:opacity-0">
              {index < actions.length - 1 && <span aria-hidden="true" className="absolute top-[25px] bottom-1.5 left-[9px] w-px bg-[repeating-linear-gradient(to_bottom,#0000003d_0_2px,transparent_2px_4px)] dark:bg-[repeating-linear-gradient(to_bottom,#ffffff47_0_2px,transparent_2px_4px)]" />}
              {desktop && <span aria-hidden="true" className={cn("absolute -inset-x-2 -top-2 -z-10 rounded-[10px] ", index < actions.length - 1 ? "bottom-1.5" : "-bottom-2.5", selected === action.id && "bg-[#f3f4f5] dark:bg-white/8")} />}
              <button type="button" aria-current={selected === action.id || undefined} onClick={() => open(action)} data-testid={`activity-step-${action.actionIndex}`}
                className={cn("group flex w-full min-w-0 items-start gap-2.5 text-start text-[13px] leading-[18px] text-[#5b5d60] transition-opacity duration-150 active:opacity-50 dark:text-[#a8a8a8]", index < actions.length - 1 && "pb-4")}>
                <StepIcon status={action.status} />
                <span className="min-w-0 flex-1 pt-px">
                  <span className="line-clamp-2 font-semibold wrap-anywhere">{action.title}</span>
                  {action.subtitle && <span className="mt-1 block truncate" title={action.subtitle}>{action.subtitle}</span>}
                </span>
                <ChevronRight aria-hidden="true" strokeWidth={1.5} className="mt-px -me-1 size-[17px] shrink-0 text-[#00040966] group-hover:text-[#111112] dark:text-white/40 dark:group-hover:text-white" />
              </button>
            </li>
          ))}
        </ol>
        {current && <CurrentStep key={current.startedAt} current={current} follows={actions.length > 0} />}
      </div>
    ))}
    {running && currents.size === 0 && !steps.actions.some(({ status }) => status === "running")
      // Between two steps, and before the first one, the work itself goes on.
      ? <p role="status" data-testid="activity-working" className="flex items-center gap-2.5 text-[13px] leading-[18px] font-semibold text-[#5b5d60] dark:text-[#a8a8a8]"><WorkingMark />正在工作</p>
      : steps.loading && steps.actions.length === 0 && <Loading />}
    {steps.error && <div className="flex flex-col items-start gap-2">
      <Failure message={steps.error} />
      <Button type="button" variant="glass" size="sm" onClick={retry}>重试读取步骤</Button>
    </div>}
  </div>;
}

/** What the executor is doing now, after its steps, with the time it has taken so far. */
function CurrentStep({ current, follows }: { current: ActivityCurrent; follows: boolean }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  return <div data-testid="activity-current" className={cn("flex min-w-0 items-start gap-2.5 text-[13px] leading-[18px] text-[#5b5d60] dark:text-[#a8a8a8]", follows && "mt-4")}>
    <WorkingMark label="进行中" />
    <span className="min-w-0 flex-1 pt-px">
      <span role="status" className="line-clamp-2 font-semibold wrap-anywhere">{current.label}</span>
      <span className="mt-1 block truncate tabular-nums">{[current.phase, elapsedText(now - Date.parse(current.startedAt))].filter(Boolean).join(" · ")}</span>
    </span>
  </div>;
}

function StepIcon({ status }: { status: string }) {
  if (status === "running") return <WorkingMark label="进行中" />;
  const failedStep = status === "failed";
  const Icon = failedStep ? CircleX : CircleCheck;
  return <Icon role="img" aria-hidden={false} aria-label={failedStep ? "失败" : "完成"} strokeWidth={2}
    className={cn("size-[19px] shrink-0 motion-safe:transition-[opacity,scale] motion-safe:duration-300 motion-safe:ease-out motion-safe:starting:scale-50 motion-safe:starting:opacity-0", failedStep ? "text-[#d9534f]" : "text-[#25a24f] dark:text-[#4cc274]")} />;
}
