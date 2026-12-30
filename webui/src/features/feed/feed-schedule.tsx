import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, api } from "@/client/api";
import type { FeedSchedule } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { FormSheet } from "@/components/ui/form-sheet";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { term } from "@/lib/skin-theme";

type ScheduleDraft = Omit<FeedSchedule, "revision" | "updatedAt" | "maxHourlyPulses">;

function scheduleDraft(schedule: FeedSchedule): ScheduleDraft {
  const { enabled, time, timeZone, revision, policy, notifyEdition } = schedule;
  const initialZone = revision === 0 && !enabled && timeZone === "UTC";
  return { enabled, notifyEdition, time, timeZone: initialZone ? Intl.DateTimeFormat().resolvedOptions().timeZone || timeZone : timeZone, policy: policy ?? "activity" };
}

function matches(left: ScheduleDraft, right: ScheduleDraft) {
  return left.enabled === right.enabled && left.time === right.time && left.timeZone === right.timeZone && left.policy === right.policy;
}

function validZone(zone: string) {
  if (!zone || /^[+-]/.test(zone)) return false;
  try {
    new Intl.DateTimeFormat(undefined, { timeZone: zone });
    return true;
  } catch {
    return false;
  }
}

export function ScheduleEditor({ schedule, loadError, read, saved, close, signal }: {
  schedule?: FeedSchedule;
  loadError: string;
  read: () => Promise<FeedSchedule | undefined>;
  saved: (schedule: FeedSchedule) => void;
  close: () => void;
  signal?: AbortSignal;
}) {
  const [base, setBase] = useState(schedule);
  const [draft, setDraft] = useState(schedule && scheduleDraft(schedule));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const changed = Boolean(base && draft && !matches(draft, scheduleDraft(base)));
  const zoneInvalid = Boolean(draft && !validZone(draft.timeZone.trim()));

  useEffect(() => {
    if (schedule && !changed && schedule.revision !== base?.revision) {
      setBase(schedule);
      setDraft(scheduleDraft(schedule));
    }
  }, [schedule, base?.revision, changed]);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!draft || !base || !changed || saving || zoneInvalid || !signal || signal.aborted) return;
    setSaving(true);
    setError("");
    try {
      const value = await api.updateFeedSchedule({ ...draft, timeZone: draft.timeZone.trim(), revision: base.revision }, signal);
      if (!signal.aborted) {
        saved(value);
        close();
      }
    } catch (failure) {
      if (signal.aborted) return;
      if (failure instanceof APIError && failure.status === 409) {
        const latest = await read();
        if (!signal.aborted) {
          if (latest) setBase(latest);
          setError(latest ? "编发设置已更新，已保留你的修改。确认后可重新保存。" : "编发设置已更新，请先重新读取。");
        }
      } else setError(errorMessage(failure));
    } finally {
      if (!signal.aborted) setSaving(false);
    }
  }

  return <FormSheet title="编发设置" note close={close} locked={saving} submit={(event) => void submit(event)}
    description={base?.maxHourlyPulses
      ? `主版按指定时区在后台编发。近期活跃时，之后最多再发 ${base.maxHourlyPulses} 篇。`
      : `${term.feed}会按指定时区编发。关闭页面后，服务仍会处理已开启的计划。`}
    action={{ label: saving ? "正在保存" : "保存", disabled: !draft || !changed || !draft.time || zoneInvalid || saving }}>
    {draft ? <>
      <FieldGroup>
        <Field orientation="horizontal">
          <Input id="feed-schedule-enabled" type="checkbox" className="size-4" checked={draft.enabled} disabled={saving}
            onChange={(event) => setDraft({ ...draft, enabled: event.target.checked })} />
          <FieldLabel htmlFor="feed-schedule-enabled">开启定时编发</FieldLabel>
        </Field>
        <Field><FieldLabel htmlFor="feed-schedule-time">{base?.maxHourlyPulses ? "主版时间" : "每日时间"}</FieldLabel>
          <Input id="feed-schedule-time" type="time" value={draft.time} required disabled={saving}
            onChange={(event) => setDraft({ ...draft, time: event.target.value })} /></Field>
        <Field data-invalid={zoneInvalid}><FieldLabel htmlFor="feed-schedule-time-zone">时区</FieldLabel>
          <Input id="feed-schedule-time-zone" value={draft.timeZone} placeholder="Asia/Shanghai" autoComplete="off" required disabled={saving}
            aria-invalid={zoneInvalid} onChange={(event) => setDraft({ ...draft, timeZone: event.target.value })} /></Field>
      </FieldGroup>
      {error && <Failure message={error} />}
      {loadError && <Button type="button" variant="outline" size="sm" disabled={saving} onClick={() => void read().then((value) => {
        if (value) { setBase(value); setError(""); }
      })}>重新读取编发设置</Button>}
    </> : loadError ? <><Failure message={loadError} /><Button type="button" variant="outline" onClick={() => void read()}>重新读取编发设置</Button></> : <Loading />}
  </FormSheet>;
}
