import { useCallback, useEffect, useRef, useState } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError } from "@/client/api";
import { formatDate, formatState } from "@/client/format";
import { Badge } from "@/components/ui/badge";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { DesktopCard } from "@/components/ui/desktop-card";
import { deleteDynamicSchedule, dynamicPublicationChanged, pauseDynamicSchedule, readDynamicScheduleRuns, readDynamicSchedules } from "./dynamic-app-api";
import type { DynamicSchedule, DynamicScheduleRun } from "./dynamic-app-api";
import { term } from "@/lib/skin-theme";

const timeout = 12_000;

function requestSignal(controller: AbortController) {
  return AbortSignal.any([controller.signal, AbortSignal.timeout(timeout)]);
}

function readError(failure: unknown, subject: string) {
  if (failure instanceof APIError && failure.status === 404) return `${subject}已不可用。`;
  return `暂时无法读取${subject}，请重试。`;
}

const runErrors: Record<string, string> = {
  get publication_changed() { return `${term.app}已发布新版。`; },
  schedule_deleted: "定时刷新已删除。",
  get app_unavailable() { return `${term.app}已不可用。`; },
  app_operation_not_found: "找不到对应的刷新动作。",
  get app_state_changed() { return `执行期间${term.app}数据已更新。`; },
  get app_runtime_busy() { return `${term.app}服务正忙。`; },
  get app_public_search_permission_denied() { return `${term.app}或排期权限已禁止公开检索。`; },
  app_task_forbidden: "刷新动作缺少所需权限。",
  app_capability_forbidden: "刷新动作缺少所需权限。",
};

/** 定时刷新 for a dynamic app, opened from the desktop's app menu; phones do not offer it, as on iOS. */
export function DynamicAppSchedules({ appID, close }: { appID: string; close: () => void }) {
  const [schedules, setSchedules] = useState<DynamicSchedule[]>();
  const [reading, setReading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [changeError, setChangeError] = useState("");
  const [changing, setChanging] = useState(false);
  const [selection, setSelection] = useState<string>();
  const [deletion, setDeletion] = useState<string>();
  const request = useRef<AbortController>(undefined);
  const pendingDeletion = schedules?.find(({ id }) => id === deletion);
  const disabled = reading || changing || Boolean(loadError);

  const read = useCallback(async () => {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setReading(true);
    setLoadError("");
    try {
      const result = await readDynamicSchedules(appID, requestSignal(controller));
      if (!controller.signal.aborted) setSchedules(result);
    } catch (failure) {
      if (!controller.signal.aborted) setLoadError(readError(failure, "定时刷新排期"));
    } finally {
      if (request.current === controller) {
        request.current = undefined;
        setReading(false);
      }
    }
  }, [appID]);

  useEffect(() => { void read(); }, [read]);
  useEffect(() => () => {
    request.current?.abort();
    request.current = undefined;
  }, []);

  async function change(schedule: DynamicSchedule, action: "pause" | "resume" | "delete") {
    if (disabled || request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setChanging(true);
    setChangeError("");
    try {
      if (action === "delete") {
        await deleteDynamicSchedule(appID, schedule.id, requestSignal(controller));
        if (controller.signal.aborted) return;
        setSchedules((previous) => previous?.filter(({ id }) => id !== schedule.id));
        setDeletion(undefined);
      } else {
        const next = await pauseDynamicSchedule(appID, schedule.id, action === "pause", requestSignal(controller));
        if (controller.signal.aborted) return;
        setSchedules((previous) => previous?.map((item) => item.id === next.id ? next : item));
      }
    } catch (failure) {
      if (!controller.signal.aborted) setChangeError(dynamicPublicationChanged(failure)
        ? "这个排期已随新版发布失效。"
        : "暂时无法确认排期操作的结果，请根据重新读取的排期确认。");
    } finally {
      if (request.current === controller) {
        request.current = undefined;
        setChanging(false);
        void read();
      }
    }
  }

  const body = <>
    {loadError && <Failure message={loadError} />}
    {changeError && !pendingDeletion && <Failure message={changeError} />}
    {reading && <Loading inline={Boolean(schedules)} label="正在读取定时刷新排期" />}
    {schedules?.length === 0 && !loadError && !reading && <p className="text-sm text-muted-foreground">这个{term.app}还没有定时刷新排期。</p>}
    {schedules && schedules.length > 0 && <ul className="divide-y divide-border">
      {schedules.map((schedule) => <li key={schedule.id} className="grid gap-2 py-3 first:pt-0 last:pb-0">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="min-w-0 wrap-anywhere font-medium">{schedule.action}</span>
          <Badge variant="secondary">{schedule.status === "stale" ? "已失效" : formatState(schedule.status)}</Badge>
        </div>
        <p className="wrap-anywhere text-sm text-muted-foreground">
          {schedule.runAt ? <time dateTime={schedule.runAt}>单次 · {formatDate(schedule.runAt)}</time>
            : <span>周期 · {schedule.cron} · {schedule.timeZone}</span>}
        </p>
        <div className="flex flex-wrap gap-x-3 gap-y-1 text-sm text-muted-foreground">
          {schedule.status === "active" && schedule.nextRunAt && <time dateTime={schedule.nextRunAt}>
            下次 · {formatDate(schedule.nextRunAt)}
          </time>}
          {schedule.maxRuns !== undefined && <span>已触发 {schedule.scheduledRuns} / {schedule.maxRuns} 次</span>}
        </div>
        <div className="flex flex-wrap gap-2">
          {(schedule.status === "active" || schedule.status === "paused") &&
            <Button type="button" variant="outline" size="sm" disabled={disabled}
              onClick={() => void change(schedule, schedule.status === "active" ? "pause" : "resume")}>
              {schedule.status === "active" ? "暂停" : "恢复"}
            </Button>}
          <Button type="button" variant="quiet" size="sm" aria-expanded={selection === schedule.id}
            onClick={() => setSelection((previous) => previous === schedule.id ? undefined : schedule.id)}>
            运行记录
          </Button>
          <Button type="button" variant="quiet" size="sm" disabled={disabled} onClick={() => {
            setChangeError("");
            setDeletion(schedule.id);
          }}>删除</Button>
        </div>
        {selection === schedule.id && <ScheduleRuns appID={appID} scheduleID={schedule.id} />}
      </li>)}
    </ul>}
    <Button type="button" variant="outline" size="sm" className="self-start" disabled={reading || changing}
      onClick={() => { setChangeError(""); void read(); }}>
      {loadError ? "重试读取排期" : "刷新排期"}
    </Button>
  </>;
  const deletionSheet = pendingDeletion && <ConfirmSheet title="删除定时刷新？" action="删除" pending={changing} error={changeError || loadError}
    message={`删除「${pendingDeletion.action}」的排期后，不再安排新的刷新。已更新的${term.app}内容会保留。`}
    close={() => setDeletion(undefined)} confirm={() => void change(pendingDeletion, "delete")} />;
  return <DesktopCard title="定时刷新" description={`这个${term.app}的定时刷新`} className="max-w-[600px]" close={close}>
    <div className="flex flex-col gap-4">
      <p className="text-[#676c6c] dark:text-[#adadad]">你可以在聊天中请助理安排这个{term.app}的定时刷新。</p>
      {body}
    </div>
    {deletionSheet}
  </DesktopCard>;
}

function ScheduleRuns({ appID, scheduleID }: { appID: string; scheduleID: string }) {
  const [runs, setRuns] = useState<DynamicScheduleRun[]>();
  const [next, setNext] = useState<string>();
  const [failedBefore, setFailedBefore] = useState<string>();
  const [reading, setReading] = useState(true);
  const [failure, setFailure] = useState("");
  const request = useRef<AbortController>(undefined);

  const read = useCallback(async (before?: string) => {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setReading(true);
    setFailure("");
    try {
      const page = await readDynamicScheduleRuns(appID, scheduleID, before, requestSignal(controller));
      if (controller.signal.aborted) return;
      setRuns((previous) => before ? [...(previous ?? []), ...page.runs] : page.runs);
      setNext(page.nextCursor);
    } catch (error) {
      if (controller.signal.aborted) return;
      setFailedBefore(before);
      setFailure(readError(error, "运行记录"));
    } finally {
      if (request.current === controller) {
        request.current = undefined;
        setReading(false);
      }
    }
  }, [appID, scheduleID]);

  useEffect(() => {
    void read();
    return () => {
      request.current?.abort();
      request.current = undefined;
    };
  }, [read]);

  return <section aria-label="运行记录" className="grid gap-2 rounded-lg bg-muted/50 p-3">
    {reading && <Loading inline={Boolean(runs)} label="正在读取运行记录" />}
    {failure && <Failure message={failure} />}
    {runs?.length === 0 && !reading && !failure && <p className="text-sm text-muted-foreground">这个排期还没有运行记录。</p>}
    {runs && runs.length > 0 && <ol className="divide-y divide-border">
      {runs.map((run) => <li key={run.scheduledAt} className="grid gap-1 py-2 first:pt-0 last:pb-0">
        <div className="flex flex-wrap items-center gap-2">
          <span>{formatState(run.status)}</span>
          <time dateTime={run.scheduledAt} className="text-muted-foreground">计划 · {formatDate(run.scheduledAt)}</time>
        </div>
        <div className="flex flex-wrap gap-x-3 text-muted-foreground">
          <time dateTime={run.startedAt}>开始 · {formatDate(run.startedAt)}</time>
          {run.finishedAt && <time dateTime={run.finishedAt}>结束 · {formatDate(run.finishedAt)}</time>}
          {run.attempts > 1 && <span>尝试 {run.attempts} 次</span>}
        </div>
        {run.error && <p className="text-muted-foreground">{Object.hasOwn(runErrors, run.error) ? runErrors[run.error] : "刷新未成功。"}</p>}
      </li>)}
    </ol>}
    <div className="flex flex-wrap gap-2">
      {failure ? <Button type="button" variant="outline" size="sm" disabled={reading} onClick={() => void read(failedBefore)}>重试读取记录</Button> : <>
        {runs && <Button type="button" variant="quiet" size="sm" disabled={reading} onClick={() => void read()}>刷新记录</Button>}
        {next && <Button type="button" variant="outline" size="sm" disabled={reading}
          onClick={() => void read(next)}>查看更早的运行</Button>}
      </>}
    </div>
  </section>;
}
