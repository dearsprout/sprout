import { Check } from "@/components/ui/icons";
import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { nativeShell, postNative } from "@/lib/native-shell";

/**
 * Mac client preferences inside 设置 → 通用 (应用行为, 快捷键, 关于) and the
 * 文件访问权限 page. The shell answers `prefs.get` with a `prefs` event and re-sends it after every change.
 */
export type NativePrefs = {
  version: string;
  launchAtLogin: boolean;
  menuBarExtra: boolean;
  floatingButton: boolean;
  hotKey: string;
  hotKeyState: "registered" | "conflict" | "off";
  hotKeys: { id: string; title: string }[];
  permissions: Record<NativePermission, "granted" | "denied" | "unknown">;
  serviceAddress: string;
};
export type NativePermission = "files" | "microphone" | "notifications";

export function useNativePrefs() {
  const [prefs, setPrefs] = useState<NativePrefs>();
  useEffect(() => {
    if (!nativeShell) return;
    const listener = (event: Event) => {
      const detail = (event as CustomEvent<{ type?: string; values?: NativePrefs }>).detail;
      if (detail?.type === "prefs" && detail.values) setPrefs(detail.values);
    };
    window.addEventListener("sprout-native", listener);
    postNative({ type: "prefs.get" });
    // Permissions can change in System Settings while the page is open.
    const refresh = () => { if (document.visibilityState === "visible") postNative({ type: "prefs.get" }); };
    window.addEventListener("focus", refresh);
    return () => { window.removeEventListener("sprout-native", listener); window.removeEventListener("focus", refresh); };
  }, []);
  return prefs;
}

const card = "overflow-hidden rounded-[16px] bg-[#efefef] px-[14px] py-1.5 dark:bg-[#2a2a2c]";
const rowClass = "flex min-h-[52px] items-center justify-between gap-4 py-[9px]";
// The desktop settings rows: 14/18 title, 12/16 detail.
const rowDetail = "text-[12px] leading-4 text-[#646568] dark:text-[#adadad]";
const secondary = "text-[13px] leading-[18px] text-[#00040996] dark:text-[#adadad]";

function Section({ title, children, footer }: { title: string; children: ReactNode; footer?: ReactNode }) {
  return (
    <section className="flex flex-col gap-1.5">
      <h2 className="text-[14px] leading-5 font-semibold text-[#696a6d] dark:text-[#adadad]">{title}</h2>
      <div className={card}>{children}</div>
      {footer && <p className={cn("px-1", secondary)}>{footer}</p>}
    </section>
  );
}

function Toggle({ label, detail, value, change }: { label: string; detail?: string; value: boolean; change: (value: boolean) => void }) {
  return (
    <div className={rowClass}>
      <div className="min-w-0">
        <p className="text-[14px] leading-[18px]">{label}</p>
        {detail && <p className={rowDetail}>{detail}</p>}
      </div>
      <button type="button" role="switch" aria-checked={value} aria-label={label} onClick={() => change(!value)}
        className={cn("relative h-[23px] w-9 shrink-0 rounded-full transition-colors duration-150",
          value ? "bg-linear-to-r from-[#0064d4] to-[#4553e4]" : "bg-[#0008144a] dark:bg-white/40")}>
        <span className={cn("absolute top-[2px] size-[19px] rounded-full bg-white shadow transition-[inset-inline-start] duration-150", value ? "start-[15px]" : "start-[2px]")} />
      </button>
    </div>
  );
}

/** 通用 additions shown only in the Mac client. */
export function NativeGeneralSettings() {
  const prefs = useNativePrefs();
  if (!nativeShell) return null;
  if (!prefs) return <p className={secondary}>正在读取客户端设置…</p>;
  const set = (key: string, value: unknown) => postNative({ type: "prefs.set", key, value });
  return (
    <>
      <Section title="服务">
        <div className={rowClass}>
          <div className="min-w-0">
            <p className="text-[14px] leading-[18px]">Sprout 服务</p>
            <p className={cn(rowDetail, "truncate")}>{prefs.serviceAddress}</p>
          </div>
          <button type="button" onClick={() => postNative({ type: "service.change" })}
            className="shrink-0 text-[14px] font-medium text-[#0064d4] hover:underline dark:text-[#1793ff]">更换服务…</button>
        </div>
      </Section>
      <Section title="应用行为">
        <Toggle label="开机运行" detail="登录这台 Mac 后自动打开 Sprout" value={prefs.launchAtLogin} change={(value) => set("launchAtLogin", value)} />
        <Toggle label="在菜单栏中显示" detail="在屏幕顶部显示 Sprout 图标" value={prefs.menuBarExtra} change={(value) => set("menuBarExtra", value)} />
        <Toggle label="显示浮动按钮" detail="关闭窗口后，点浮动按钮继续使用 Sprout" value={prefs.floatingButton} change={(value) => set("floatingButton", value)} />
      </Section>
      <Section title="快捷键" footer={prefs.hotKeyState === "conflict" ? "这个组合已被其他应用占用，请换一个。" : undefined}>
        <div className={rowClass}>
          <p className="text-[14px] leading-[18px]">快速聊天</p>
          <select aria-label="快速聊天快捷键" value={prefs.hotKey} onChange={(event) => set("hotKey", event.target.value)}
            className="rounded-[8px] bg-transparent py-1 ps-2 pe-1 text-end text-[14px] outline-none focus-visible:ring-2 focus-visible:ring-sky-700/60">
            {prefs.hotKeys.map(({ id, title }) => <option key={id} value={id}>{title}</option>)}
          </select>
        </div>
      </Section>
      <Section title="关于">
        <div className={rowClass}><p className="text-[14px] leading-[18px]">版本 {prefs.version}</p></div>
      </Section>
    </>
  );
}

/** 设置 → 通知 in the Mac client: system notifications, granted in System Settings. */
export function NativeNotificationSettings() {
  const prefs = useNativePrefs();
  if (!prefs) return <p className={secondary}>正在读取客户端设置…</p>;
  return (
    <Section title="通知" footer={prefs.permissions.notifications === "denied" ? "Sprout 的通知已在系统设置中关闭。" : undefined}>
      <PermissionRow kind="notifications" label="允许通知" detail="助理回复你或做完任务时发通知" state={prefs.permissions.notifications} />
    </Section>
  );
}

const pages = {
  files: {
    intro: "开启完全磁盘访问权限后，Sprout 可以读取这台 Mac 上的文件和应用数据。",
    rows: [{ kind: "files", label: "完全磁盘访问权限", detail: "允许 Sprout 访问你的文件和本地应用" }],
  },
} as const;

/** 设置 → 文件访问权限 in the Mac client. */
export function NativePermissionSettings({ page }: { page: keyof typeof pages }) {
  const prefs = useNativePrefs();
  if (!nativeShell) return <p className={secondary}>这项设置只在 Sprout Mac 客户端中提供。</p>;
  const { intro, rows } = pages[page];
  return (
    <Section title="需要权限" footer={intro}>
      {rows.map(({ kind, label, detail }) => (
        <PermissionRow key={kind} kind={kind} label={label} detail={detail} state={prefs?.permissions[kind] ?? "unknown"} />
      ))}
    </Section>
  );
}

function PermissionRow({ kind, label, detail, state }: { kind: NativePermission; label: string; detail: string; state: string }) {
  return (
    <div className={rowClass}>
      <div className="min-w-0">
        <p className="text-[14px] leading-[18px]">{label}</p>
        <p className={rowDetail}>{detail}</p>
      </div>
      {state === "granted"
        ? <span className="flex items-center gap-1 text-[13px] text-[#00a919]"><Check aria-hidden="true" className="size-4" />已允许</span>
        : <button type="button" onClick={() => postNative({ type: "permission.request", kind })}
          className="shrink-0 text-[14px] font-medium text-[#0064d4] hover:underline dark:text-[#1793ff]">打开系统设置</button>}
    </div>
  );
}
