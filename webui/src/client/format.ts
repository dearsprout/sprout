import type { Work } from "./api";

const dateFormat = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "short" });

export function formatDate(value: string) {
  const time = new Date(value);
  return Number.isNaN(time.getTime()) ? "" : dateFormat.format(time);
}

/** The time today, otherwise the day, with the year when it is another one. */
export function dayLabel(value: string, now = new Date()) {
  const time = new Date(value);
  if (Number.isNaN(time.getTime())) return "";
  if (time.toDateString() === now.toDateString()) return time.toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
  const day = `${time.getMonth() + 1}月${time.getDate()}日`;
  return time.getFullYear() === now.getFullYear() ? day : `${time.getFullYear()}年${day}`;
}

export function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : "请求失败，请重试";
}

export const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

export function isActiveWork(state: string) {
  return ["queued", "running", "claimed", "pending", "accepted"].includes(state);
}

export function cancellableChat(work: Work[]) {
  const active = work.filter((item) => item.kind === "chat" && isActiveWork(item.state));
  return active.find((item) => item.state === "running") ?? active.at(-1);
}

export function formatState(state: string) {
  const labels: Record<string, string> = {
    active: "已启用",
    pending: "待处理",
    pending_delivery: "待送达",
    scheduled: "已安排",
    queued: "排队中",
    claimed: "执行中",
    running: "执行中",
    completed: "已完成",
    done: "已完成",
    failed: "失败",
    succeeded: "已完成",
    cancelled: "已取消",
    delivered: "已送达",
    paused: "已暂停",
    expired: "已过期",
  };
  return labels[state] ?? state;
}
