import { useCallback, useEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { UpdateMode, UpdateStatus } from "@/client/types";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { SettingsGroup, settingsSecondary } from "@/components/ui/settings-group";
import { updateModes, updateNotice, updateText, updating } from "./update-text";

const pollInterval = 1_500;
const row = "flex min-h-13 items-center justify-between gap-4 border-b border-black/8 text-[16px] last:border-0 md:text-[14px] dark:border-white/12";

/** The new version, for the card in 设置. The service looks for it once a day. */
export function useAvailableUpdate(ready: boolean) {
  const [version, setVersion] = useState<string>();
  useEffect(() => {
    if (!ready) return;
    const controller = new AbortController();
    void api.updateStatus(controller.signal).then((status) => {
      if (!controller.signal.aborted) setVersion(status.state === "available" && status.mode !== "off" ? status.latestVersion : undefined);
    }, () => {});
    return () => controller.abort();
  }, [ready]);
  return version;
}

/** 服务配置 › 软件更新: the running version, a manual check, and how new versions are installed. */
export function ServiceUpdate({ ready }: { ready: boolean }) {
  const [status, setStatus] = useState<UpdateStatus>();
  const [unreachable, setUnreachable] = useState(false);
  const [operation, setOperation] = useState<string>();
  const [confirming, setConfirming] = useState(false);
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState("");

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await api.updateStatus(signal);
      if (signal?.aborted) return;
      setStatus(next);
      setUnreachable(false);
    } catch {
      if (!signal?.aborted) setUnreachable(true);
    }
  }, []);

  const active = status !== undefined && updating(status);
  useEffect(() => {
    if (!ready && !active) return;
    const controller = new AbortController();
    void load(controller.signal);
    const timer = active ? window.setInterval(() => void load(controller.signal), pollInterval) : undefined;
    return () => {
      controller.abort();
      window.clearInterval(timer);
    };
  }, [ready, active, load]);

  async function change(action: () => Promise<UpdateStatus>) {
    setPending(true);
    setFailure("");
    try {
      const next = await action();
      setStatus(next);
      return next;
    } catch (error) {
      setFailure(error instanceof APIError ? error.message : "未能连接服务，请重试。");
    } finally {
      setPending(false);
    }
  }

  async function install() {
    const next = await change(api.applyUpdate);
    setOperation(next?.operationId);
    setConfirming(false);
  }

  const notice = failure ? { ok: false, text: failure } : status && updateNotice(status, operation);
  // The result comes in below the group, which can be the last thing in a short window.
  const result = useRef<HTMLDivElement>(null);
  useEffect(() => { result.current?.scrollIntoView({ block: "nearest" }); }, [notice?.text]);

  if (!status) return null;
  const available = status.state === "available";
  return <>
    <SettingsGroup title="软件更新" footer={status.mode === "auto" ? "空闲时自动安装新版本，安装时 Sprout 会重新启动。" : undefined}>
      <div className={row}>
        <span>当前版本</span>
        <span className={`min-w-0 truncate ${settingsSecondary}`}>{status.currentVersion}</span>
      </div>
      <div className={row}>
        <span role="status" className="min-w-0">
          {updateText(status, unreachable)}
          {available && status.releaseNotesUrl && <a href={status.releaseNotesUrl} target="_blank" rel="noreferrer"
            className="ms-2 text-[#0064d4] hover:underline dark:text-[#1793ff]">更新内容</a>}
        </span>
        {!active && <Button type="button" variant="secondary" size="sm" disabled={pending || unreachable} data-testid={available ? "update-install" : "update-check"}
          onClick={() => available ? setConfirming(true) : void change(() => api.checkUpdate())}>{available ? "更新" : "检查更新"}</Button>}
      </div>
      <label className={row}>
        <span>更新方式</span>
        <select value={status.mode} disabled={pending || active || unreachable} onChange={(event) => void change(() => api.setUpdateMode(event.target.value as UpdateMode))}
          className={`rounded-[8px] bg-transparent py-1 ps-2 pe-1 text-end outline-none focus-visible:ring-2 focus-visible:ring-sky-700/60 ${settingsSecondary}`}>
          {Object.entries(updateModes).map(([mode, label]) => <option key={mode} value={mode}>{label}</option>)}
        </select>
      </label>
    </SettingsGroup>
    {notice && <div ref={result} className="-mt-3 scroll-mb-4 flex items-center gap-2 px-1">
      <p role={notice.ok ? "status" : "alert"} className={`text-[13px] leading-[18px] ${notice.ok ? settingsSecondary : "text-[#c02038] dark:text-[#ff5a66]"}`}>{notice.text}</p>
      {notice.ok && <Button type="button" variant="secondary" size="sm" onClick={() => window.location.reload()}>刷新页面</Button>}
    </div>}
    {confirming && <ConfirmSheet title={`更新到 ${status.latestVersion}？`} message="Sprout 会等当前任务结束，再安装并重新启动。安装失败时自动恢复到现在的版本。"
      action="更新" safe pending={pending} close={() => setConfirming(false)} confirm={() => void install()} testID="update-confirm" />}
  </>;
}
