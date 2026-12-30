import type { UpdateMode, UpdateStatus } from "@/client/types";

export const updateModes: Record<UpdateMode, string> = {
  notify: "有新版本时提示",
  auto: "自动更新",
  off: "不检查",
};

/** Checking or installing: the status is read again until it ends. */
export const updating = ({ state }: UpdateStatus) => ["checking", "downloading", "waiting", "installing"].includes(state);

/** One line for the current state. While installing, the service restarts and does not answer for a moment. */
export function updateText(status: UpdateStatus, unreachable = false) {
  if (unreachable && updating(status)) return "正在重新启动";
  switch (status.state) {
    case "checking": return "正在检查";
    case "downloading": return `正在下载 ${status.progress}%`;
    case "waiting": return "等待当前任务结束";
    case "installing": return "正在安装";
    case "available": return `可更新到 ${status.latestVersion}`;
    default: return status.lastCheckedAt && !status.error ? "已是最新版本" : "尚未检查";
  }
}

/** What went wrong, or that the update started here has finished. */
export function updateNotice(status: UpdateStatus, operation?: string): { ok: boolean; text: string } | undefined {
  if (updating(status)) return undefined;
  const { lastResult } = status;
  if (lastResult && operation && lastResult.id === operation && lastResult.success) return { ok: true, text: `已更新到 ${lastResult.toVersion}。` };
  const problem = status.error ?? (lastResult && !lastResult.success ? lastResult.error : undefined);
  return problem && { ok: false, text: problem.error };
}
