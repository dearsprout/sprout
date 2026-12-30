import { useEffect, useState } from "react";
import type { MouseEvent, ReactNode } from "react";
import { api } from "@/client/api";
import type { MessageCard, Task } from "@/client/api";
import { Glyph } from "@/components/ui/glyph";
import { scheduleSummary } from "@/features/tasks/task-time";
import { cn } from "@/lib/utils";

const tile = "grid size-10 shrink-0 place-items-center rounded-[10px] bg-white text-[#3c3e40] dark:bg-white/10 dark:text-[#e4e4e6]";

/**
 * One linked record under a reply, as iOS `RecordCard`: an icon, its name over what it is, and an arrow when it opens.
 * It has the reply's own fill, like the connector and model cards.
 */
export function RecordCard({ icon, picture, title, detail, radius, fill, label, open, keepComposerFocus }: {
  icon: ReactNode; /** `icon` brings its own background. */ picture?: boolean; title: string; detail?: string; radius: string; fill?: string;
  label?: string; open?: () => void; keepComposerFocus?: (event: MouseEvent) => void;
}) {
  const body = <>
    <span aria-hidden="true" className={picture ? "grid size-10 shrink-0 place-items-center" : tile}>{icon}</span>
    <span className="flex min-w-0 flex-1 flex-col gap-0.5">
      <span className="line-clamp-2 text-[15px] leading-5 font-medium wrap-anywhere">{title}</span>
      {detail && <span className="line-clamp-2 text-[13px] leading-[18px] wrap-anywhere text-[#676c6c] dark:text-[#adadad]">{detail}</span>}
    </span>
    {open && <Glyph name="chevron.right" size={16} className="shrink-0 text-[#676c6c]/70 dark:text-[#adadad]/70" />}
  </>;
  const shape = "flex w-full min-w-0 items-center gap-3 p-3 text-start text-[#111112] dark:text-[#f4f4f4]";
  return <div style={{ borderRadius: radius, backgroundColor: fill }} className={cn("w-[320px] max-w-full min-w-0 overflow-hidden", !fill && "bg-[#f0f0f2] dark:bg-[#2c2c2e]")}>
    {open ? <button type="button" aria-label={label} onClick={open} data-keep-composer-focused={keepComposerFocus ? true : undefined} onMouseDown={keepComposerFocus}
      style={{ borderRadius: radius }}
      className={cn(shape, "transition-colors hover:bg-black/4 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-sky-700 dark:hover:bg-white/5 dark:focus-visible:outline-sky-400")}>{body}</button>
      : <div className={shape}>{body}</div>}
  </div>;
}

/** The last read schedules, so a card that scrolls back into view has its text at once. */
const schedules = new Map<string, string>();

function scheduleText(task: Task) {
  if (task.archivedAt) return "已归档";
  if (task.state === "cancelled") return "已取消";
  if (task.state === "completed") return "已完成";
  return task.state === "paused" ? `已暂停 · ${scheduleSummary(task)}` : scheduleSummary(task);
}

/** When a scheduled task runs; “定时任务” until that is known and when the task is gone. */
export function useTaskSchedule(reference: MessageCard, sessionID?: string) {
  const id = reference.kind === "task" ? reference.id : undefined;
  const [text, setText] = useState(() => id && schedules.get(id));
  useEffect(() => {
    if (!id || !sessionID) return;
    const controller = new AbortController();
    void api.task(sessionID, id, controller.signal).then((task) => {
      if (controller.signal.aborted) return;
      const next = scheduleText(task);
      schedules.set(id, next);
      setText(next);
    }, () => undefined);
    return () => controller.abort();
  }, [id, sessionID]);
  return text || "定时任务";
}
