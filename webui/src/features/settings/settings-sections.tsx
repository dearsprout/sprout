import { Switch } from "radix-ui";
import { useCallback, useEffect, useId, useState } from "react";
import { APIError, api } from "@/client/api";
import type { BrowserCookieStatus, WebNotificationStatus } from "@/client/api";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { nativeShell } from "@/lib/native-shell";
import { NativeNotificationSettings } from "./native-preferences";
import type { ServiceStatus } from "@/features/connection/use-service-connection";
import { SettingsGroup } from "@/components/ui/settings-group";
import { VoiceSettings } from "@/features/identity/voice-settings";
import { NotificationPermissionDenied, disableWebPush, enableWebPush, subscriptionID, webPushSupport } from "@/features/notifications/web-push";
import { setBackgroundVoice, useBackgroundVoice } from "@/features/voice/voice-preferences";

/** The settings pages backed by docs/tech/api/http-sse.md: 声音, 浏览器 and 通知. */

export const footnote = "px-1 text-[13px] leading-[18px] text-stone-600 dark:text-[#adadad]";
const card = "rounded-[21px] bg-white px-[18px] dark:bg-[#262626]";
const row = "flex min-h-14 items-center justify-between gap-3 py-1";
export function SettingSwitch({ checked, disabled, onChange, labelledBy, testID }: {
  checked: boolean;
  disabled?: boolean;
  onChange?: (checked: boolean) => void;
  labelledBy: string;
  testID: string;
}) {
  return <Switch.Root checked={checked} disabled={disabled} aria-labelledby={labelledBy} onCheckedChange={onChange} data-testid={testID}
    className="group grid h-11 w-12 shrink-0 place-items-center rounded-full focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400 disabled:cursor-not-allowed disabled:opacity-50">
    <span className="flex h-6 w-11 items-center rounded-full bg-stone-300 group-data-[state=checked]:bg-[#111112] dark:bg-[#4a4a4a] dark:group-data-[state=checked]:bg-[#f4f4f4]">
      <Switch.Thumb className="block size-4 translate-x-1 rounded-full bg-white dark:bg-[#262626] shadow-sm motion-safe:transition-transform data-[state=checked]:translate-x-6 rtl:-translate-x-1 rtl:data-[state=checked]:-translate-x-6" />
    </span>
  </Switch.Root>;
}

const unsupported = (failure: unknown) => failure instanceof APIError && (failure.status === 404 || failure.status === 405);

/** 声音: 后台语音, then the voices. Call and dictation models are chosen under 服务配置 › 模型配置. */
export function VoicePage({ serviceStatus, serviceAddress }: { serviceStatus: ServiceStatus; serviceAddress: string }) {
  const backgroundVoice = useBackgroundVoice();
  const backgroundLabel = useId();
  return <>
    <SettingsGroup title="语音">
      <div className="flex min-h-13 items-center justify-between gap-4">
        <span id={backgroundLabel} className="text-[16px] md:text-[14px]">后台语音</span>
        <SettingSwitch checked={backgroundVoice} onChange={setBackgroundVoice} labelledBy={backgroundLabel} testID="voice-background" />
      </div>
    </SettingsGroup>
    <VoiceSettings serviceReady={serviceStatus === "ready"} serviceAddress={serviceAddress} />
  </>;
}

const cookieReasons: Record<string, string> = {
  browser_unavailable: "云端浏览器当前不可用。",
  browser_active: "云端浏览器正在使用。请先结束浏览器窗口或等待任务完成。",
};

/** 浏览器: one action, 清除云端浏览器 Cookie, confirmed first. Site permissions stay in 权限. */
export function BrowserSettings({ ready }: { ready: boolean }) {
  const [status, setStatus] = useState<BrowserCookieStatus | "unsupported">();
  const [loadError, setLoadError] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [clearing, setClearing] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; text: string }>();

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoadError(false);
    try {
      const value = await api.browserCookies(signal);
      if (!signal?.aborted) setStatus(value);
    } catch (failure) {
      if (signal?.aborted) return;
      if (unsupported(failure)) setStatus("unsupported");
      else setLoadError(true);
    }
  }, []);

  useEffect(() => {
    if (!ready) return;
    const controller = new AbortController();
    void load(controller.signal);
    const foreground = () => { if (!document.hidden) void load(); };
    document.addEventListener("visibilitychange", foreground);
    return () => {
      controller.abort();
      document.removeEventListener("visibilitychange", foreground);
    };
  }, [ready, load]);

  async function clear() {
    setClearing(true);
    setResult(undefined);
    try {
      const { clearedAt } = await api.clearBrowserCookies();
      const time = new Date(clearedAt);
      setResult({ ok: true, text: Number.isNaN(time.getTime()) ? "已清除云端浏览器 Cookie。"
        : `已于 ${time.toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })} 清除云端浏览器 Cookie。` });
      setConfirming(false);
    } catch (failure) {
      const code = failure instanceof APIError ? failure.code : undefined;
      setResult({ ok: false, text: cookieReasons[code ?? ""] ?? "未能清除，请重试。" });
      setConfirming(false);
    } finally {
      setClearing(false);
      void load();
    }
  }

  const clearable = status !== undefined && status !== "unsupported" && status.clearable;
  const reason = status === "unsupported" ? "当前服务暂不支持清除云端浏览器 Cookie。"
    : status && !status.clearable ? cookieReasons[status.reason ?? ""] ?? "暂时无法清除云端浏览器 Cookie。" : "";
  return <section aria-label="Cookies" className="flex flex-col gap-2">
    <h2 className="px-1 text-[15px] font-semibold">Cookies</h2>
    <div className={card}>
      <button type="button" disabled={!clearable || clearing || !ready} data-testid="browser-clear-cookies" onClick={() => setConfirming(true)}
        className="flex min-h-14 w-full items-center text-start text-[17px] text-[#c02038] disabled:cursor-not-allowed disabled:text-stone-400 dark:text-[#ff5a66] dark:disabled:text-[#6b6b6b]">
        清除云端浏览器 Cookie
      </button>
    </div>
    {result && <p role={result.ok ? "status" : "alert"} className={result.ok ? footnote : "px-1 text-[13px] leading-[18px] text-[#d9534f]"}>{result.text}</p>}
    {reason && <p className={footnote}>{reason}</p>}
    {loadError && <div className="flex items-center gap-2 px-1">
      <p className={footnote}>无法读取云端浏览器状态。</p>
      <Button type="button" variant="secondary" size="sm" onClick={() => void load()}>重试</Button>
    </div>}
    {confirming && <ConfirmSheet title="清除云端浏览器 Cookie？" message="云端浏览器中已登录的网站需要重新登录。此操作无法撤销。" action="清除" pending={clearing}
      close={() => setConfirming(false)} confirm={() => void clear()} testID="browser-clear-cookies-confirm" />}
  </section>;
}

const pushReasons = {
  insecure: "网页通知需要通过 HTTPS 访问 Sprout。",
  unsupported: "此浏览器不支持网页通知。在 iPhone 和 iPad 上，请先将 Sprout 添加到主屏幕。",
} as const;

/** 通知: one switch. The Mac client uses system notifications; a browser subscribes to Web Push. */
export function NotificationSettings({ ready }: { ready: boolean }) {
  if (nativeShell) return <NativeNotificationSettings />;
  return <WebNotificationSettings ready={ready} />;
}

function WebNotificationSettings({ ready }: { ready: boolean }) {
  const support = webPushSupport();
  const [status, setStatus] = useState<WebNotificationStatus | "unsupported">();
  const [loadError, setLoadError] = useState(false);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const label = useId();

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoadError(false);
    try {
      const value = await api.webNotifications(subscriptionID(), signal);
      if (!signal?.aborted) setStatus(value);
    } catch (failure) {
      if (signal?.aborted) return;
      if (unsupported(failure)) setStatus("unsupported");
      else setLoadError(true);
    }
  }, []);

  useEffect(() => {
    if (!ready) return;
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [ready, load]);

  async function change(enabled: boolean) {
    if (!status || status === "unsupported" || busy) return;
    setBusy(true);
    setNotice("");
    try {
      if (enabled) await enableWebPush(status.vapidPublicKey);
      else await disableWebPush();
    } catch (failure) {
      setNotice(failure instanceof NotificationPermissionDenied
        ? "浏览器未允许通知。请在浏览器的网站设置中允许 Sprout 发送通知。"
        : failure instanceof APIError && failure.status === 409 ? "这个浏览器的通知已登记给另一个订阅，请稍后重试。"
        : enabled ? "无法开启通知，请重试。" : "无法关闭通知，请重试。");
    } finally {
      await load();
      setBusy(false);
    }
  }

  const available = support === "supported" && status !== undefined && status !== "unsupported" && status.available;
  const blocked = support === "supported" && typeof Notification !== "undefined" && Notification.permission === "denied";
  const reason = support !== "supported" ? pushReasons[support]
    : status === "unsupported" ? "当前服务暂不支持网页通知。"
    : status && !status.available ? "当前服务尚未配置网页通知。" : "";
  return <section aria-label="通知" className="flex flex-col gap-2">
    <div className={`${card} ${row}`}>
      <span id={label} className="text-[17px]">允许通知</span>
      <SettingSwitch checked={status !== undefined && status !== "unsupported" && status.enabled} disabled={!available || busy || !ready}
        onChange={(value) => void change(value)} labelledBy={label} testID="settings-notifications" />
    </div>
    <p className={footnote}>助理回复你或做完任务时，会发通知告诉你。</p>
    {reason && <p className={footnote}>{reason}</p>}
    {available && blocked && <p className={footnote}>浏览器已阻止 Sprout 的通知，请在浏览器的网站设置中允许。</p>}
    {notice && <p role="alert" className="px-1 text-[13px] leading-[18px] text-[#d9534f]">{notice}</p>}
    {loadError && <div className="flex items-center gap-2 px-1">
      <p className={footnote}>无法读取通知设置。</p>
      <Button type="button" variant="secondary" size="sm" onClick={() => void load()}>重试</Button>
    </div>}
  </section>;
}
