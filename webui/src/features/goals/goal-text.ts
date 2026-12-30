import type { Goal, GoalEntry, GoalStatus } from "@/client/api";
import { term } from "../../lib/skin-theme.ts";

/**
 * Goal wording shared by rows and details, as iOS `SproutGoal` extensions in GoalText.swift: a missing
 * title falls back to the body's first line, and the body never repeats the heading underneath it.
 */
export function goalHeading(goal: Pick<Goal, "title" | "body">) {
  if (goal.title) return goal.title;
  return goal.body.split(/\r\n|\r|\n/u)[0] ?? goal.body;
}

/** The body without the heading line (or nothing when the body is just the heading). */
export function goalDetailText(goal: Pick<Goal, "title" | "body">) {
  const text = goal.body.trim();
  const heading = goalHeading(goal);
  if (text === heading) return undefined;
  const newline = text.search(/\r\n|\r|\n/u);
  if (newline >= 0 && text.slice(0, newline) === heading) return text.slice(newline).trim() || undefined;
  return text || undefined;
}

/** Subtitle under a row when subtitles are on: the summary, else the body without the heading. */
export function goalListPreview(goal: Pick<Goal, "title" | "body" | "summary">) {
  return goal.summary || goalDetailText(goal);
}

const statusLabels: Record<GoalStatus, string> = { active: "进行中", paused: "已暂停", completed: "已完成", archived: "已归档" };

export function goalStatusLabel(status: GoalStatus) {
  return statusLabels[status];
}

/** Shown for any non-active goal (paused, completed, archived); active goals need no label. */
export function goalStatusPresentation(status: GoalStatus) {
  return status === "active" ? undefined : statusLabels[status];
}

export function goalCompletionAction(status: GoalStatus) {
  return status === "completed" ? `重新打开${term.goal}` : "标记为完成";
}

/** The row subtitle iOS shows: preview when subtitles are on, else the status of a goal that is not finished. */
export function goalRowSubtitle(goal: Pick<Goal, "title" | "body" | "summary" | "status">, subtitles: boolean) {
  return (subtitles ? goalListPreview(goal) : undefined) ?? (goal.status === "completed" ? undefined : goalStatusPresentation(goal.status));
}

/**
 * A timeline entry's title and detail (iOS `GoalDetailScreen.entryRow`).
 */
export function goalEntryText(entry: Pick<GoalEntry, "kind" | "title" | "body">, tracking: boolean) {
  if (entry.kind === "created") return { title: tracking ? `新增${term.tracking}` : `设定${term.goal}`, detail: entry.body };
  if (entry.title) return { title: entry.title, detail: entry.body };
  const lines = entry.body.split(/\r\n|\r|\n/u).filter((line) => line.length > 0);
  return lines.length > 1 ? { title: lines[0], detail: lines.slice(1).join("\n") } : { title: "记录进展", detail: entry.body };
}

const attention = {
  user_action_required: "待你处理",
  new_information: "有新进展",
  does_not_need_attention: "暂无需处理",
};

export function attentionLabel(kind: Goal["attentionKind"]) {
  return attention[kind];
}

export function reviewTime(value: string | null) {
  if (!value) return undefined;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return undefined;
  return date.toLocaleString("zh-CN", { dateStyle: "medium", timeStyle: "short", hour12: false });
}
