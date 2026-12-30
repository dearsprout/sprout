import { useCallback, useEffect, useId, useState } from "react";
import type { ReactNode } from "react";
import { api, streamWatcherUpdates } from "@/client/api";
import type { Watcher, WatcherDetail, WatcherRun } from "@/client/api";
import { BottomSheet, ConfirmSheet } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { SheetCircle } from "@/components/ui/detent-sheet";
import { Loading } from "@/components/ui/feedback";
import { Glyph } from "@/components/ui/glyph";
import { Switch } from "@/components/ui/switch";
import { mobileRow } from "@/features/activity/activity-list";
import { WatcherMark } from "@/features/activity/marks";
import { cn } from "@/lib/utils";
import { Row, action, card, divider, secondary } from "./task-sheet";
import { formatTaskDay, formatTaskTime, scheduleInterval } from "./task-time";

type Watchers = { list?: Watcher[]; replace: (watcher: Watcher) => void; remove: (id: string) => void };

/** The panel shows the last list at once when it reopens. */
let cached: Watcher[] | undefined;

/** The watchers of every chat, kept up to date while the panel is open. */
export function useWatchers(paused: boolean): Watchers {
  const [list, setList] = useState(cached);
  const update = useCallback((change: (old: Watcher[]) => Watcher[]) => setList((old) => cached = change(old ?? [])), []);
  useEffect(() => {
    if (paused) return;
    const controller = new AbortController();
    const { signal } = controller;
    let close: (() => void) | undefined;
    let timer: number | undefined;
    let revision = 0;
    let round = 0;
    function later(delay: number) {
      window.clearTimeout(timer);
      timer = window.setTimeout(() => void read(), delay);
    }
    async function read() {
      const current = ++round;
      try {
        const next = await api.watchers(signal);
        if (signal.aborted) return;
        if (current === round && next.revision >= revision) {
          revision = next.revision;
          update(() => next.watchers);
        }
        close ??= streamWatcherUpdates(next.revision, () => later(80));
      } catch {
        if (!signal.aborted) later(10_000);
      }
    }
    void read();
    return () => {
      controller.abort();
      close?.();
      window.clearTimeout(timer);
    };
  }, [paused, update]);
  return {
    list,
    replace: (watcher) => update((old) => old.map((item) => item.id === watcher.id ? watcher : item)),
    remove: (id) => update((old) => old.filter((item) => item.id !== id)),
  };
}

const statusLabels: Record<string, string> = { silent: "无变化", wake: "发现变化", failed: "检查失败" };
const statusLabel = (status: string) => statusLabels[status] ?? "尚未检查";
const triggerLabels: Record<string, string> = { baseline: "首次检查", manual: "手动检查", dry_run: "试运行" };

function cadence(watcher: Watcher) {
  if (watcher.trigger === "event") return "收到匹配内容时触发";
  return `${scheduleInterval(watcher) ?? "定期"}检查`;
}

const rowLimit = 3;

export function WatcherSection({ watchers, mobile }: { watchers: Watchers; mobile: boolean }) {
  const { list, replace, remove } = watchers;
  const heading = useId();
  const [open, setOpen] = useState(true);
  const [all, setAll] = useState(false);
  const [selected, setSelected] = useState<string>();
  const watcher = list?.find((item) => item.id === selected);
  if (!list?.length) return null;
  const rows = all ? list : list.slice(0, rowLimit);
  return <section aria-labelledby={heading} className="min-w-0" data-testid="watchers">
    {mobile ? <h3 id={heading} className="px-4">
      <button type="button" aria-expanded={open} onClick={() => setOpen((value) => !value)}
        className="flex min-h-[30px] w-full items-center justify-between gap-2 text-start text-[17px] leading-[22px] font-semibold">
        {list.length}个监听器
        <Glyph name="chevron.down" size={18} className={cn("text-[#00040996] transition-transform duration-[170ms] dark:text-[#adadad]", !open && "rotate-180")} />
      </button>
    </h3> : <h3 id={heading} className="flex min-h-[38px] items-center px-4 pt-2 text-[16px] leading-[22px] font-medium">监听器</h3>}
    {(!mobile || open) && <>
      <ul className={cn("flex flex-col", !mobile && "gap-px px-2")}>
        {rows.map((item) => {
          const state = item.isEnabled ? `${cadence(item)}${item.trigger === "script" ? ` · ${statusLabel(item.lastStatus)}` : ""}` : "已停用";
          return <li key={item.id}>
            <button type="button" onClick={() => setSelected(item.id)} className={mobile ? mobileRow
              : "flex min-h-14 w-full items-start gap-2 rounded-[10px] p-2 text-start outline-none hover:bg-[#f3f4f5] focus-visible:ring-2 focus-visible:ring-sky-700 dark:hover:bg-[#2c2c2e]"}>
              {mobile ? <WatcherMark /> : <span className="grid size-10 shrink-0 place-items-center overflow-hidden rounded-[10px] bg-[#f3f4f5] dark:bg-[#2c2c2e]"><WatcherMark /></span>}
              <span className={cn("flex min-w-0 flex-1 flex-col", mobile && "gap-[3px]")}>
                <span className={cn("line-clamp-2 font-medium wrap-anywhere", mobile ? "text-[17px] leading-[22px]" : "text-[14px] leading-5")}>{item.name}</span>
                <span className={cn("text-[13px]", mobile ? "leading-[18px] text-[#9a9c9f] dark:text-[#7c7c80]" : "leading-5 text-[#686a6d] dark:text-[#adadad]")}>{state}</span>
              </span>
            </button>
          </li>;
        })}
      </ul>
      {list.length > rowLimit && <Button type="button" variant="quiet" onClick={() => setAll((value) => !value)}
        className={cn("mx-2 h-11 w-[calc(100%-16px)] px-2 text-[#111112] dark:text-[#f4f4f4]", mobile && "text-[15px] font-semibold")}>
        {all ? "收起" : "全部监听器"}
      </Button>}
    </>}
    {watcher && <WatcherSheet key={watcher.id} watcher={watcher} replace={replace} close={() => setSelected(undefined)}
      removed={() => { setSelected(undefined); remove(watcher.id); }} />}
  </section>;
}

/** iOS `WatcherDetail`: what is watched, whether it runs, its latest checks, and what the assistant then does. */
function WatcherSheet({ watcher, replace, removed, close }: { watcher: Watcher; replace: (watcher: Watcher) => void; removed: () => void; close: () => void }) {
  const [detail, setDetail] = useState<WatcherDetail>();
  const [failed, setFailed] = useState(false);
  const [round, setRound] = useState(0);
  /** The value the switch was moved to, until the service answers. */
  const [requested, setRequested] = useState<boolean>();
  const [actionError, setActionError] = useState("");
  const [allRuns, setAllRuns] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [removeError, setRemoveError] = useState("");
  const enabled = requested ?? watcher.isEnabled;
  const runs = detail?.runs ?? [];

  // Every change of the watcher arrives as a new object from the list.
  useEffect(() => {
    const controller = new AbortController();
    api.watcher(watcher.id, controller.signal).then((next) => { setDetail(next); setFailed(false); },
      () => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [watcher, round]);

  async function change(value: boolean) {
    setRequested(value);
    setActionError("");
    try {
      replace(await api.enableWatcher(watcher.id, value));
    } catch {
      setActionError(value ? "未能启用。请确认主动跟进已开启、命令执行未停用，或在聊天中让助理重新创建。" : "未能停用，请重试。");
    } finally {
      setRequested(undefined);
    }
  }

  async function remove() {
    setRemoving(true);
    setRemoveError("");
    try {
      await api.deleteWatcher(watcher.id);
      removed();
    } catch {
      setRemoving(false);
      setRemoveError("监听器没有删除成功，请重试。");
    }
  }

  return <BottomSheet title={watcher.name} description="监听器详情" grabber={false} close={close} data-testid="watcher-sheet">
    <SheetCircle label="关闭监听器" onClick={close} />
    <div className="flex min-w-0 flex-col pb-3">
      <h2 className="pe-11 text-[18px] leading-6 font-semibold wrap-anywhere">{watcher.name}</h2>
      <p className={cn("mt-0.5 pe-11 text-[14px] leading-5 wrap-anywhere", secondary)}>{cadence(watcher)}{watcher.sessionTitle && ` · ${watcher.sessionTitle}`}</p>
      {!enabled && watcher.disabledReason && <p className={cn("mt-2 text-[14px] leading-5 wrap-anywhere", secondary)}>{watcher.disabledReason}</p>}
      <div className={cn(card, "mt-5 flex min-h-14 items-center justify-between px-4")}>
        <span aria-hidden="true" className="text-[17px]">{enabled ? "已启用" : "已停用"}</span>
        <Switch checked={enabled} label="启用监听器" disabled={requested !== undefined} change={(value) => void change(value)} />
      </div>
      {actionError && <p role="alert" className="pt-2 text-[13px] leading-[18px] text-[#d3303c] dark:text-[#ff6961]">{actionError}</p>}
      {failed ? <div className="mt-3 flex flex-col items-start gap-1.5">
        <p role="alert" className={cn("text-[13px] leading-[18px]", secondary)}>无法读取监听器详情。</p>
        <Button type="button" variant="glass" size="sm" onClick={() => setRound((value) => value + 1)}>重试</Button>
      </div> : !detail && <Loading page />}
      {detail && <>
        {watcher.trigger === "script" && <div className={cn(card, "mt-3")}>
          {runs.length === 0 && <p className={cn("px-4 py-4", secondary)}>尚未检查</p>}
          {(allRuns ? runs : runs.slice(0, rowLimit)).map((run, index) => <RunRow key={run.seq} run={run} first={index === 0} />)}
          {runs.length > rowLimit && <button type="button" aria-expanded={allRuns} onClick={() => setAllRuns((value) => !value)}
            className={cn("flex h-[54px] w-full items-center px-4 text-start text-[17px]", divider)}>{allRuns ? "收起检查记录" : "更多检查记录"}</button>}
        </div>}
        <Disclosure title="触发后做什么">{detail.prompt || detail.notification}</Disclosure>
        {watcher.trigger === "script" ? <Disclosure title="监听脚本" code>{detail.script}</Disclosure> : <Disclosure title="匹配内容">{detail.match}</Disclosure>}
      </>}
      <div className="sticky bottom-0 -mx-5 mt-5 border-t border-black/10 bg-[#fcfcfc] px-5 pt-3 dark:border-white/12 dark:bg-[#292929]">
        <button type="button" onClick={() => { setRemoveError(""); setConfirming(true); }} className={cn(action, "text-[#d3303c] dark:text-[#ff6961]")}>删除</button>
      </div>
    </div>
    {confirming && <ConfirmSheet title="删除监听器？" message={`删除后，“${watcher.name}”不会再检查。`} action="删除监听器" pending={removing} error={removeError}
      close={() => setConfirming(false)} confirm={() => void remove()} testID="watcher-delete-confirm" />}
  </BottomSheet>;
}

/** One check; a failed one opens to say why. */
function RunRow({ run, first }: { run: WatcherRun; first: boolean }) {
  const [open, setOpen] = useState(false);
  const problem = [run.error, run.stderr].filter(Boolean).join("\n");
  return <div className={first ? undefined : divider}>
    <Row day={formatTaskDay(run.startedAt, undefined)} status={statusLabel(run.status)} open={problem ? () => setOpen((value) => !value) : undefined}
      time={[formatTaskTime(run.startedAt, undefined, "time"), triggerLabels[run.trigger]].filter(Boolean).join(" · ")} />
    {open && <p className={cn("px-4 pb-4 text-[13px] leading-[18px] whitespace-pre-wrap wrap-anywhere", secondary)}>{problem}</p>}
  </div>;
}

function Disclosure({ title, code = false, children }: { title: string; code?: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  if (!children) return null;
  return <div className={cn(card, "mt-3 shrink-0")}>
    <button type="button" aria-expanded={open} onClick={() => setOpen((value) => !value)} className="flex h-[54px] w-full items-center justify-between px-4 text-start text-[17px]">
      {title}<Glyph name="chevron.down" size={20} className={cn("transition-transform duration-[170ms]", secondary, open && "rotate-180")} />
    </button>
    {open && (code ? <pre className={cn("overflow-x-auto px-4 pb-4 font-mono text-[12px] leading-[18px]", secondary)}>{children}</pre>
      : <p className={cn("px-4 pb-4 whitespace-pre-wrap wrap-anywhere", secondary)}>{children}</p>)}
  </div>;
}
