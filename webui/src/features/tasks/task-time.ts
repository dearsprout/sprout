import type { Task } from "@/client/api";

/**
 * One time basis for a scheduled task everywhere it is shown: the directory row, the details and its run
 * history. Like iOS (`AssistantPanel` task cadence), instants are shown in the task's own IANA zone. When
 * that zone is not the browser's, the zone name is appended, so "08:00 UTC" never reads as local time.
 * Invalid or missing zones fall back to the browser zone without a label.
 */
export type TaskTimeStyle = "dateTime" | "time";

function canonicalZone(zone: string | undefined) {
  if (!zone?.trim()) return undefined;
  try {
    return new Intl.DateTimeFormat("en-US", { timeZone: zone.trim() }).resolvedOptions().timeZone;
  } catch {
    return undefined;
  }
}

export function browserZone() {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
}

/** The zone a task's times are shown in, and whether it needs a label next to the time. */
export function taskTimeZone(taskZone: string | undefined, localZone = browserZone()) {
  const zone = canonicalZone(taskZone);
  const local = canonicalZone(localZone) ?? localZone;
  return { zone: zone ?? local, labelled: Boolean(zone && zone !== local) };
}

function zoneLabel(date: Date, zone: string) {
  const part = new Intl.DateTimeFormat("zh-CN", { timeZone: zone, timeZoneName: "short" })
    .formatToParts(date).find((item) => item.type === "timeZoneName")?.value;
  // Offsets (GMT+8) are clearer than translated names; UTC and named zones stay as Intl prints them.
  return part || zone;
}

export function formatTaskTime(value: string | undefined, taskZone: string | undefined,
  style: TaskTimeStyle = "dateTime", localZone = browserZone()) {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  const { zone, labelled } = taskTimeZone(taskZone, localZone);
  const options: Intl.DateTimeFormatOptions = style === "time"
    ? { timeStyle: "short", timeZone: zone }
    : { dateStyle: "short", timeStyle: "short", timeZone: zone };
  const text = new Intl.DateTimeFormat("zh-CN", options).format(date);
  return labelled ? `${text} ${zoneLabel(date, zone)}` : text;
}

export function scheduleInterval(task: Pick<Task, "cron" | "intervalSeconds">): string | undefined {
  const interval = task.intervalSeconds ?? 0;
  if (task.cron?.trim() || !Number.isSafeInteger(interval) || interval <= 0) return;
  let remaining = interval;
  let label = "每";
  for (const [seconds, unit] of [[86_400, "天"], [3_600, "小时"], [60, "分钟"], [1, "秒"]] as const) {
    const count = Math.floor(remaining / seconds);
    if (count) label += `${count}${unit}`;
    remaining %= seconds;
  }
  return label;
}

const weekdayNames = ["日", "一", "二", "三", "四", "五", "六", "日"];

/**
 * The panel's cadence words (“今天 10:23 · 每日”). Only cron rules with a fixed minute and hour are put in words;
 * anything else keeps its exact rule rather than being called 每日.
 */
export function cadenceLabel(task: Pick<Task, "cron" | "intervalSeconds">): string | undefined {
  const interval = scheduleInterval(task);
  if (interval) return interval;
  const cron = task.cron?.trim();
  if (!cron) return;
  const [minute, hour, monthDay, month, weekday, ...rest] = cron.split(/\s+/u);
  const any = (field?: string) => field === "*" || field === "?";
  if (rest.length || !/^\d{1,2}$/u.test(minute ?? "") || !/^\d{1,2}$/u.test(hour ?? "")) return `Cron ${cron}`;
  if (any(monthDay) && any(month) && any(weekday)) return "每日";
  if (any(monthDay) && any(month) && /^[0-7](?:[,-][0-7])*$/u.test(weekday ?? "")) {
    if (weekday === "1-5") return "工作日";
    if (weekday === "0,6" || weekday === "6,0" || weekday === "6,7") return "周末";
    const days = weekday!.split(",").flatMap((part) => {
      const [from, to] = part.split("-").map(Number);
      return to === undefined ? [from] : Array.from({ length: Math.max(0, to - from + 1) }, (_, index) => from + index);
    });
    return `每周${[...new Set(days.map((day) => weekdayNames[day]))].join("、")}`;
  }
  if (/^\d{1,2}$/u.test(monthDay ?? "") && any(month) && any(weekday)) return `每月${Number(monthDay)}日`;
  return `Cron ${cron}`;
}

/**
 * The details subtitle (“Daily at {time}” → “每天09:00”): the repeat rule with the run time, or the date and time
 * of a one-off task. Rules that cannot be put in words keep their exact text.
 */
export function scheduleSummary(task: Pick<Task, "dueAt" | "timeZone" | "cron" | "intervalSeconds">, localZone = browserZone()) {
  const interval = scheduleInterval(task);
  if (interval) return interval;
  const rule = cadenceLabel(task);
  if (!rule) return formatTaskTime(task.dueAt, task.timeZone, "dateTime", localZone);
  if (rule.startsWith("Cron ")) return task.timeZone ? `${rule} · ${task.timeZone}` : rule;
  const time = formatTaskTime(task.dueAt, task.timeZone, "time", localZone);
  return time ? `${rule} ${time}` : rule;
}

/** iOS `ScheduleText.day`: “12月23日 周三”, in the task's own zone. */
export function formatTaskDay(value: string | undefined, taskZone: string | undefined) {
  const date = new Date(value ?? "");
  if (Number.isNaN(date.getTime())) return "";
  const timeZone = taskTimeZone(taskZone).zone;
  const part = (options: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat("zh-CN", { timeZone, ...options }).format(date);
  return `${part({ month: "long", day: "numeric" })} ${part({ weekday: "short" })}`;
}
