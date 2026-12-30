import { ChevronRight } from "@/components/ui/icons";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import type { ServiceConnection, ServiceStatus } from "@/features/connection/use-service-connection";
import { QuotaBar, useMainQuota } from "@/features/models/quota";
import { useAvailableUpdate } from "./service-update";

const statusLabels: Record<ServiceStatus, { label: string; color: string }> = {
  checking: { label: "正在连接", color: "bg-stone-400" },
  ready: { label: "已连接", color: "bg-emerald-500" },
  unconnected: { label: "未连接", color: "bg-amber-500" },
  disconnected: { label: "已断开连接", color: "bg-red-500" },
};

function ConnectionStatus({ connection }: { connection: ServiceConnection }) {
  const { label, color } = statusLabels[connection.status];
  return <span role="status" data-testid="sprout-service-status" className="flex shrink-0 items-center gap-2 text-[15px]">
    <span aria-hidden="true" className={cn("size-2 rounded-full", color)} />{label}
  </span>;
}

/** The whole card opens 服务配置. */
export function ServiceConnectionSummary({ connection, model, configure }: { connection: ServiceConnection; model?: string; configure: () => void }) {
  const quota = useMainQuota(connection.status === "ready");
  const update = useAvailableUpdate(connection.status === "ready");
  return <button type="button" onClick={configure}
    className="flex w-full flex-col rounded-[21px] bg-white px-[19px] text-start hover:bg-stone-50 focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-sky-700 dark:bg-[#262626] dark:hover:bg-[#303030] dark:focus-visible:outline-sky-400">
    <span className="flex w-full items-center gap-3 py-4">
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-2 text-[17px] font-semibold">服务配置
          {update && <span className="rounded-full bg-[#0064d4] px-2 py-0.5 text-[12px] leading-4 font-medium text-white">有新版本</span>}
        </span>
        <span className="block truncate text-[15px] text-stone-600 dark:text-[#adadad]">{connection.address}</span>
      </span>
      <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-stone-500 dark:text-[#adadad] rtl:rotate-180" strokeWidth={1.65} />
    </span>
    <span className="flex min-h-12 w-full items-center justify-between gap-4 border-t border-black/8 dark:border-white/12">
      <ConnectionStatus connection={connection} />
      <span className="truncate text-[15px] text-stone-600 dark:text-[#adadad]">{model || "由服务端提供"}</span>
    </span>
    {quota.length > 0 && <span className="flex w-full flex-col gap-3 pt-0.5 pb-4">{quota.map((item) => <QuotaBar key={item.id} quota={item} compact />)}</span>}
  </button>;
}

export function ServiceConnectionDetails({ connection, done }: { connection: ServiceConnection; done: () => void }) {
  function recheck() {
    connection.check();
    done();
  }

  return (
    <div className="flex flex-col gap-3 rounded-[20px] bg-white dark:bg-[#262626] p-4">
      <div className="flex items-center justify-between gap-3">
        <h3 className="text-[17px] font-semibold">当前服务</h3>
        <ConnectionStatus connection={connection} />
      </div>
      <p className="text-[15px] break-all text-[#676c6c] dark:text-[#adadad]">{connection.address}</p>
      <Button type="button" variant="secondary" onClick={recheck} className="min-h-12 w-full rounded-full text-[17px] font-semibold">重新检查</Button>
    </div>
  );
}
