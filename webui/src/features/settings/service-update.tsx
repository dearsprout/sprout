import { useEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { UpdateMode, UpdateStatus } from "@/client/types";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { SettingsGroup, settingsSecondary } from "@/components/ui/settings-group";
import { updateModes, updateNotice, updateText, updating } from "./update-text";
import { currentInstallation, publishStatus, refreshStatus, useUpdateStatus } from "./update-status";

const row = "flex min-h-(--spacing-row) items-center justify-between gap-4 border-b border-border text-base last:border-0";

/** 服务配置 › 服务端更新: the running version, a manual check, and how new versions are installed. */
export function ServiceUpdate({ ready }: { ready: boolean }) {
  const operation = currentInstallation();
  const { status, unreachable } = useUpdateStatus(ready || Boolean(operation));
  const [confirming, setConfirming] = useState<string>();
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState("");

  const [showingMode, setShowingMode] = useState(false);
  const active = status !== undefined && updating(status);

  async function change(action: () => Promise<UpdateStatus>, installing = false, modeChange = false) {
    setShowingMode(modeChange);
    setPending(true);
    setFailure("");
    try {
      const next = await action();
      publishStatus(next, false, installing);
    } catch (error) {
      void refreshStatus();
      setFailure(error instanceof APIError ? error.message : "未能连接服务，请重试。");
    } finally {
      setPending(false);
    }
  }

  async function install() {
    await change(api.applyUpdate, true);
    setConfirming(undefined);
  }

  function reconnect() {
    setFailure("");
    setShowingMode(false);
    void refreshStatus();
  }

  const notice = pending || active ? undefined : failure ? { ok: false, text: failure }
    : status && !showingMode && !unreachable ? updateNotice(status, operation) : undefined;
  const autoHint = !notice && !pending && !active && !unreachable && status?.mode === "auto";
  // The result comes in below the group, which can be the last thing in a short window.
  const result = useRef<HTMLDivElement>(null);
  useEffect(() => { result.current?.scrollIntoView({ block: "nearest" }); }, [notice?.text]);

  if (!status || !ready && !active) return null;
  const available = !unreachable && status.state === "available";
  return <>
    <SettingsGroup title="服务端更新">
      <div className={row}>
        <span>当前版本</span>
        <span className={`min-w-0 truncate ${settingsSecondary}`}>{status.currentVersion}</span>
      </div>
      <div className={`${row} py-1.5`}>
        <span role="status" className="min-w-0">
          {updateText(status, unreachable)}
          {available && status.releaseNotesUrl && <a href={status.releaseNotesUrl} target="_blank" rel="noreferrer"
            className="ms-2 text-link hover:underline">更新内容</a>}
        </span>
        {!active && <Button type="button" variant="secondary" size="sm" disabled={pending} data-testid={available ? "update-install" : "update-check"}
          onClick={() => unreachable ? reconnect() : available ? setConfirming(status.latestVersion) : void change(() => api.checkUpdate())}>{unreachable ? "重试" : available ? "立即更新" : "检查更新"}</Button>}
      </div>
      {active && status.state !== "checking" && <progress aria-label="服务端更新进度" className="block h-1 w-full accent-blue-500" max={100} value={status.progress} />}
      <label className={row}>
        <span>更新方式</span>
        <select value={status.mode} disabled={pending || active || unreachable} onChange={(event) => void change(() => api.setUpdateMode(event.target.value as UpdateMode), false, true)}
          className={`rounded-lg bg-transparent py-1 ps-2 pe-1 text-end outline-none focus-visible:ring-2 focus-visible:ring-ring/60 ${settingsSecondary}`}>
          {Object.entries(updateModes).map(([mode, label]) => <option key={mode} value={mode}>{label}</option>)}
        </select>
      </label>
    </SettingsGroup>
    {autoHint && <p className={`-mt-3 px-1 text-sm ${settingsSecondary}`}>空闲时自动安装新版本，安装时 Sprout 会重新启动。</p>}
    {notice && <div ref={result} className="-mt-3 scroll-mb-4 flex items-center gap-2 px-1">
      <p role={notice.ok ? "status" : "alert"} className={`text-sm ${notice.ok ? settingsSecondary : "text-destructive"}`}>{notice.text}</p>
      {notice.ok && <Button type="button" variant="secondary" size="sm" onClick={() => window.location.reload()}>刷新页面</Button>}
    </div>}
    {available && confirming && confirming === status.latestVersion && <ConfirmSheet title={`更新到 ${status.latestVersion}？`} message="Sprout 会等当前任务结束，再安装并重新启动。安装失败时自动恢复到现在的版本。"
      action="立即更新" safe pending={pending} close={() => setConfirming(undefined)} confirm={() => void install()} testID="update-confirm" />}
  </>;
}
