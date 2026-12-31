import { ChevronRight } from "@/components/ui/icons";
import { SettingsGroup } from "@/components/ui/settings-group";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import type { ServiceConnection, ServiceStatus } from "@/features/connection/use-service-connection";
import { QuotaBar, useMainQuota } from "@/features/models/quota";
import { useAvailableUpdate } from "./update-status";
import { nativeShell, nativeUpdates, nativeVersion, postNative } from "@/lib/native-shell";

const statusLabels: Record<ServiceStatus, { label: string; color: string }> = {
  checking: { label: "正在连接", color: "bg-stone-400" },
  ready: { label: "已连接", color: "bg-emerald-500" },
  unconnected: { label: "未连接", color: "bg-amber-500" },
  disconnected: { label: "已断开连接", color: "bg-red-500" },
};

function ConnectionStatus({ connection }: { connection: ServiceConnection }) {
  const { label, color } = statusLabels[connection.status];
  return <span role="status" data-testid="sprout-service-status" className="flex shrink-0 items-center gap-2 text-base">
    <span aria-hidden="true" className={cn("size-2 rounded-full", color)} />{label}
  </span>;
}

/** The whole card opens 服务配置. */
export function ServiceConnectionSummary({ connection, model, configure }: { connection: ServiceConnection; model?: string; configure: () => void }) {
  const quota = useMainQuota(connection.status === "ready");
  const { server: update } = useAvailableUpdate(connection.status === "ready");
  return <button type="button" onClick={configure}
    className="flex w-full flex-col settings-panel rounded-2xl bg-card px-[19px] text-start hover:bg-muted focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring">
    <span className="flex w-full items-center gap-3 py-4">
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-2 text-lg font-semibold">服务配置
          {update && <span className="rounded-full bg-[#0064d4] px-2 py-0.5 text-xs leading-4 font-medium text-white">有新版本</span>}
        </span>
        <span className="block truncate text-base text-muted-foreground">{connection.address}</span>
      </span>
      <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground rtl:rotate-180" strokeWidth={1.65} />
    </span>
    <span className="flex min-h-12 w-full items-center justify-between gap-4 border-t border-border">
      <ConnectionStatus connection={connection} />
      <span className="truncate text-base text-muted-foreground">{model || "由服务端提供"}</span>
    </span>
    {quota.length > 0 && <span className="flex w-full flex-col gap-3 pt-0.5 pb-4">{quota.map((item) => <QuotaBar key={item.id} quota={item} compact />)}</span>}
  </button>;
}

export function ServiceConnectionDetails({ connection, desktop = false, done }: { connection: ServiceConnection; desktop?: boolean; done?: () => void }) {
  const { server } = useAvailableUpdate(connection.status === "ready", true);
  function recheck() {
    connection.check();
    done?.();
  }

  return (
    <div className="flex flex-col gap-3 settings-panel rounded-2xl bg-card p-4">
      <div className="flex items-center justify-between gap-3">
        <h3 className="flex flex-wrap items-center gap-2 text-lg font-semibold">当前服务
          {server && <span className="rounded-full bg-link/10 px-2 py-0.5 text-xs font-medium text-link">可更新至 {server}</span>}
        </h3>
        <ConnectionStatus connection={connection} />
      </div>
      <p className="text-base break-all text-muted-foreground">{connection.address}</p>
      <div className="flex flex-wrap justify-end gap-2">
        <Button type="button" variant="secondary" onClick={recheck} className={desktop ? undefined : "min-h-12 flex-1 rounded-full text-lg font-semibold"} disabled={connection.status === "checking"}>重新检查</Button>
        {desktop && nativeShell && (
          <Button type="button" variant="secondary" onClick={() => postNative({ type: "service.change" })}>切换服务</Button>
        )}
      </div>
    </div>
  );
}

export function MacUpdate() {
  const { mac } = useAvailableUpdate(false);
  if (!nativeUpdates) return null;
  return <SettingsGroup title="Mac 客户端更新">
    <div className="flex min-h-(--spacing-row) items-center justify-between gap-2 py-1.5 text-base">
      <span>{mac ? `可更新到 ${mac}` : `当前版本 ${nativeVersion}`}</span>
      <Button type="button" variant="secondary" size="sm" onClick={() => postNative({ type: "update.check" })}>
        {mac ? "查看更新" : "检查更新"}
      </Button>
    </div>
  </SettingsGroup>;
}
