import { useEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { FeedSchedule } from "@/client/api";
import { term } from "@/lib/skin-theme";

/** An instance-wide preference, independent of the currently selected conversation. */
export function FeedNotificationSetting() {
  const [schedule, setSchedule] = useState<FeedSchedule>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const lifetime = useRef<AbortController>(null);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    void api.feedSchedule(controller.signal).then((value) => { if (!controller.signal.aborted) setSchedule(value); })
      .catch(() => { if (!controller.signal.aborted) setError(`暂时无法读取${term.feed}通知设置。`); });
    return () => controller.abort();
  }, []);
  async function save(notifyEdition: boolean) {
    const signal = lifetime.current?.signal;
    if (!schedule || saving || !signal || signal.aborted) return;
    setSaving(true); setError("");
    try {
      const value = await api.updateFeedSchedule({ ...schedule, notifyEdition }, signal);
      if (!signal.aborted) setSchedule(value);
    } catch (failure) {
      if (!signal.aborted) {
        if (failure instanceof APIError && failure.status === 409) {
          try { const value = await api.feedSchedule(signal); if (!signal.aborted) setSchedule(value); } catch { /* Retry on reopening. */ }
          if (!signal.aborted) setError("设置已更新，请核对后重新选择。");
        } else setError(`未能保存${term.feed}通知设置。`);
      }
    } finally { if (!signal.aborted) setSaving(false); }
  }
  return <div className="flex flex-col gap-2 rounded-[18px] border border-black/10 bg-[#f3f4f5] p-3 dark:border-white/14 dark:bg-[#2c2c2e]">
    <label className="flex items-center gap-3"><input type="checkbox" checked={schedule?.notifyEdition ?? false}
      disabled={!schedule || saving} onChange={(event) => void save(event.target.checked)} data-testid="feed-notify-edition" />每日{term.feed}出刊通知</label>
    <p className="text-sm text-muted-foreground">主版有新内容时通知一次，遵循设备通知权限和安静时段。</p>
    {error && <p role="status" className="text-sm text-muted-foreground">{error}</p>}
  </div>;
}
