import type { BrowserRun, BrowserStatus } from "@/client/api";

/** As iOS `SproutBrowserRun.Status.label`. */
export const browserStatuses: Record<BrowserStatus, string> = {
  starting: "正在打开",
  ready: "已打开",
  running: "正在操作",
  waiting_for_user: "等你接管",
  closed: "已关闭",
  failed: "打开失败",
  interrupted: "已断开",
};

/** As iOS `SproutBrowserRun.statusLabel`: a finished task reads 已完成, and says so while its window is still open. */
export function browserStatusLabel(run: Pick<BrowserRun, "status" | "workStatus" | "controller" | "runtime">) {
  if (run.runtime === "device" && (run.status === "closed" || run.status === "interrupted")) return "已结束";
  const completed = run.workStatus === "completed" && run.controller !== "user" && (run.status === "ready" || run.status === "closed");
  if (!completed) return browserStatuses[run.status];
  return run.status === "ready" ? "已完成 · 窗口还开着" : "已完成";
}

/** The site of a web page, empty for anything else. */
export function pageHost(address: string) {
  return /^https?:\/\//i.test(address) && URL.canParse(address) ? new URL(address).hostname : "";
}

/** The window is gone; its last picture may remain. */
export function browserEnded(status: BrowserStatus) {
  return status === "closed" || status === "failed" || status === "interrupted";
}
