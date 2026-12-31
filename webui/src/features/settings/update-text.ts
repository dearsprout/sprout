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
  if (unreachable) return updating(status) ? "正在重新启动" : "暂时无法读取版本";
  switch (status.state) {
    case "failed": return status.error?.code === "update_downgrade" && !status.latestVersion ? "暂无可用更新" : status.latestVersion ? "更新失败" : "检查失败";
    case "checking": return "正在检查";
    case "downloading": return status.progress >= 80 ? "正在校验升级文件" : `正在下载 · 总进度 ${status.progress}%`;
    case "waiting": return "等待当前任务结束";
    case "installing": return "正在安装";
    case "available": return `可更新到 ${status.latestVersion}`;
    default: return status.lastCheckedAt && !status.error ? "暂无可用更新" : "尚未检查";
  }
}

/** What went wrong, or that the update started here has finished. */
export function updateNotice(status: UpdateStatus, operation?: string): { ok: boolean; text: string } | undefined {
  if (updating(status)) return undefined;
  const { lastResult } = status;
  if (!status.error && status.state === "idle" && lastResult && operation && lastResult.id === operation && lastResult.success) return { ok: true, text: `已更新到 ${lastResult.toVersion}。` };
  const problem = status.error ?? (lastResult && operation && lastResult.id === operation && !lastResult.success ? lastResult.error : undefined);
  if (problem?.code === "update_downgrade" && (!operation || lastResult?.id !== operation)) return undefined;
  return problem && { ok: false, text: problem.error };
}

// Mac and service releases have independent build numbers and schedules.
export function availableUpdates(status: UpdateStatus | undefined, mac?: string, manual = false) {
  const server = status?.state === "available" && (manual || status.mode !== "off") ? status.latestVersion : undefined;
  return { server, mac: mac || undefined };
}
