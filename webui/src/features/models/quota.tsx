import { useEffect, useState } from "react";
import { api } from "@/client/api";
import type { ModelQuota, ModelRuntime } from "@/client/api";
import { cn } from "@/lib/utils";

/** One period of a quota, from a provider account or an agent's subscription. */
export type QuotaReading = { id: string; title: string; usedPercent?: number; unlimited?: boolean; exhausted: boolean; resetsAt?: string };

const muted = "text-[#676c6c] dark:text-[#adadad]";
const resetTime = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
const accountTitles: Record<string, string> = { interval: "5 小时额度", week: "每周额度", month: "每月额度" };
const runtimeTitle = (minutes: number) => minutes === 10080 ? "每周额度" : minutes >= 1440 ? `${Math.floor(minutes / 1440)} 天额度`
  : minutes >= 60 ? `${Math.floor(minutes / 60)} 小时额度` : "额度";

export const runtimeQuota = (runtime?: ModelRuntime): QuotaReading[] => (runtime?.windows ?? []).map(({ id, minutes, usedPercent, resetsAt }) =>
  ({ id, title: runtimeTitle(minutes), usedPercent, exhausted: usedPercent >= 100, resetsAt }));

export const accountQuota = (quota?: ModelQuota): QuotaReading[] => quota?.status !== "ok" ? [] : quota.windows.map(({ id, state, usedPercent, resetsAt }) =>
  ({ id, title: accountTitles[id] ?? id, usedPercent, unlimited: state === "unlimited", exhausted: state === "exhausted", resetsAt }));

/** `compact` is for the card on the settings root. */
export function QuotaBar({ quota, compact }: { quota: QuotaReading; compact?: boolean }) {
  return <span className={cn("flex flex-col", compact ? "gap-1.5 text-[13px] leading-[18px]" : "gap-2 py-3 text-[17px]")}>
    <span className="flex items-center justify-between gap-3">
      <span className={compact ? muted : undefined}>{quota.title}</span>
      <span className={cn("tabular-nums", muted)}>{quota.unlimited ? "不限" : quota.exhausted ? "已用完"
        : quota.usedPercent === undefined ? "未知" : `已用 ${Math.round(quota.usedPercent * 10) / 10}%`}</span>
    </span>
    {!quota.unlimited && quota.usedPercent !== undefined && <span aria-hidden="true" className="h-1 overflow-hidden rounded-full bg-black/8 dark:bg-white/12">
      <span className={cn("block h-full rounded-full", quota.exhausted ? "bg-[#c02038] dark:bg-[#ff5a66]" : "bg-[#111112] dark:bg-[#f4f4f4]")}
        style={{ width: `${Math.min(100, Math.max(0, quota.usedPercent))}%` }} />
    </span>}
    {!compact && !quota.unlimited && quota.resetsAt && <span className={cn("text-[13px]", muted)}>{resetTime.format(new Date(quota.resetsAt))} 重置</span>}
  </span>;
}

/** The quota behind the main role's model; empty while unknown or when it cannot be read. */
export function useMainQuota(ready: boolean) {
  const [quota, setQuota] = useState<QuotaReading[]>([]);
  useEffect(() => {
    if (!ready) return;
    const controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(25000)]);
    async function read() {
      const settings = await api.serviceModelSettings(signal);
      const runtime = settings.assignments.find(({ id }) => id === "main")?.effective.runtime;
      if (runtime && runtime !== "builtin") return runtimeQuota((await api.serviceRuntimes(false, signal)).runtimes?.find(({ name }) => name === runtime));
      const provider = settings.roles.find(({ id }) => id === "main")?.providerId;
      const account = settings.accounts?.find((item) => item.quota && provider !== undefined && item.providerIds.includes(provider));
      return account ? accountQuota(await api.modelQuota(account.id, false, signal)) : [];
    }
    read().then((next) => { if (!controller.signal.aborted) setQuota(next); }, () => {});
    return () => controller.abort();
  }, [ready]);
  return quota;
}
