import { AlarmClock } from "@/components/ui/icons";
import type { CardOf } from "@/client/api";

const weekdays = ["周一", "周二", "周三", "周四", "周五", "周六", "周日"];

/** As iOS `AlarmText`: the clock time, and the day, the weekdays or the length of a timer. */
export function alarmText({ schedule, expectedFireAt }: Pick<CardOf<"alarm">, "schedule" | "expectedFireAt">, now = new Date()): { time: string; day?: string } {
  const clock = (hour: number, minute: number) => `${hour}:${String(minute).padStart(2, "0")}`;
  if (schedule.kind === "weekly") {
    const days = [...new Set(schedule.weekdays ?? [])].sort();
    const text = days.join("");
    return { time: clock(schedule.hour ?? 0, schedule.minute ?? 0),
      day: text === "1234567" ? "每天" : text === "12345" ? "工作日" : text === "67" ? "周末" : days.map((day) => weekdays[day - 1]).join("、") };
  }
  const at = expectedFireAt ?? schedule.fireAt;
  const date = at ? new Date(at) : undefined;
  const time = date ? clock(date.getHours(), date.getMinutes()) : "";
  if (schedule.kind === "timer") {
    const seconds = schedule.seconds ?? 0;
    const length = [[Math.floor(seconds / 3600), "小时"], [Math.floor(seconds % 3600 / 60), "分钟"], [seconds % 60, "秒"]].filter(([n]) => n).map(([n, unit]) => `${n}${unit}`).join("");
    return date ? { time, day: length } : { time: length };
  }
  if (!date) return { time };
  const midnight = (value: Date) => new Date(value.getFullYear(), value.getMonth(), value.getDate()).getTime();
  const days = Math.round((midnight(date) - midnight(now)) / 86_400_000);
  return { time, day: days === 0 ? "今天" : days === 1 ? "明天" : `${date.getMonth() + 1}月${date.getDate()}日 ${weekdays[(date.getDay() + 6) % 7]}` };
}

/** An alarm the assistant has set on the phone, as iOS `AlarmCard`. The list of alarms is on the phone, so no button here. */
export function AlarmCard({ reference, radius, fill }: { reference: CardOf<"alarm">; radius: string; fill?: string }) {
  const { time, day } = alarmText(reference);
  return <li data-alarm={reference.id} style={{ borderRadius: radius, backgroundColor: fill }} className="w-[383px] max-w-full p-4 text-[17px] leading-[22px] text-[#111112] dark:text-[#f4f4f4]">
    <p className="flex items-center gap-2 font-semibold"><AlarmClock aria-hidden="true" className="size-[22px]" />闹钟</p>
    <hr className="my-3 border-current/12" />
    <p className="font-semibold tabular-nums">{time}</p>
    <p className="mt-1 wrap-anywhere opacity-64">{[reference.title, day].filter(Boolean).join(" · ")}</p>
  </li>;
}
