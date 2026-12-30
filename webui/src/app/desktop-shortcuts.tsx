import { useEffect, useRef } from "react";
import { DesktopCard } from "@/components/ui/desktop-card";
import { nativeShell, postNative } from "@/lib/native-shell";
import { useNativePrefs } from "@/features/settings/native-preferences";
import type { NativeCommand } from "@/lib/native-shell";
import { shortcutCommand } from "./shortcut-map";

export function useDesktopShortcuts(handle: (command: NativeCommand) => void, enabled: boolean) {
  const latest = useRef(handle);
  latest.current = handle;
  useEffect(() => {
    if (!enabled) return;
    const mac = navigator.platform.toLowerCase().includes("mac");
    const listener = (event: KeyboardEvent) => {
      if (event.defaultPrevented) return;
      const command = shortcutCommand(event, { native: nativeShell, mac });
      if (!command) return;
      event.preventDefault();
      latest.current(command);
    };
    window.addEventListener("keydown", listener);
    return () => window.removeEventListener("keydown", listener);
  }, [enabled]);
}

type Row = { label: string; keys: string; appOnly?: boolean };
// The desktop 键盘快捷键 panel, section by section. 常用 is a grey card
// of 45 pt rows; the other groups are plain 34 pt rows.
const sections: { title: string; rows: Row[]; card?: boolean }[] = [
  { title: "常用", card: true, rows: [
    { label: "打开设置", keys: "⌘,", appOnly: true },
    { label: "关闭窗口", keys: "⌘W", appOnly: true },
    { label: "收起", keys: "Esc" },
  ] },
  { title: "窗口管理", rows: [{ label: "显示或隐藏所有面板", keys: "⌘." }] },
  { title: "通用", rows: [
    { label: "与 Sprout 聊天", keys: "⌘J", appOnly: true },
    { label: "搜索 Sprout", keys: "⌘K" },
    { label: "在 Sprout 中查找", keys: "⌘F", appOnly: true },
    { label: "搜索聊天", keys: "⇧⌘K" },
    { label: "设置", keys: "⌘,", appOnly: true },
    { label: "键盘快捷键", keys: "⌘/" },
  ] },
  { title: "编辑框", rows: [{ label: "聚焦编辑框", keys: "⇧Esc" }] },
];

export function ShortcutsDialog({ close }: { close: () => void }) {
  const mod = typeof navigator !== "undefined" && !navigator.platform.toLowerCase().includes("mac");
  return (
    <DesktopCard title="键盘快捷键" data-testid="shortcuts-dialog" className="max-w-[576px]" close={close}
      description={nativeShell ? "Sprout 支持的快捷键。" : "浏览器里可用的快捷键；灰色项在 Sprout Mac 客户端中可用。"}>
        <div className="flex flex-col gap-7">
          {nativeShell && <QuickAccessRow />}
          {sections.map(({ title, rows, card }) => (
            <section key={title} aria-label={title}>
              <h3 className="mb-2.5 text-[14px] leading-5 font-semibold text-[#696a6d] dark:text-[#a5a5a8]">{title}</h3>
              <ul className={card ? "overflow-hidden rounded-[14px] bg-[#f1f1f2] dark:bg-white/[0.06]" : "flex flex-col"}>
                {rows.map(({ label, keys, appOnly }) => {
                  const unavailable = appOnly && !nativeShell;
                  return (
                    <li key={label} className={card
                      ? "flex h-[45px] items-center justify-between gap-4 px-4 text-[15px] not-first:border-t not-first:border-black/[0.06] dark:not-first:border-white/8"
                      : "flex h-[34px] items-center justify-between gap-4 text-[16px]"}>
                      <span className={unavailable ? "text-[#a0a2a5] dark:text-[#6e6e72]" : undefined}>{label}</span>
                      <kbd className="shrink-0 font-[inherit] tracking-wide text-[#696a6d] dark:text-[#a5a5a8]">
                        {mod ? keys.replace("⌘", "Ctrl").replace("⇧", "Shift").replace("⌥", "Alt") : keys}
                      </kbd>
                    </li>
                  );
                })}
              </ul>
            </section>
          ))}
        </div>
    </DesktopCard>
  );
}

/** 快捷键 → 快速访问: the Mac client's quick chat hot key, editable here. */
function QuickAccessRow() {
  const prefs = useNativePrefs();
  if (!prefs) return null;
  return (
    <section aria-label="快捷键">
      <h3 className="mb-2.5 text-[14px] leading-5 font-semibold text-[#696a6d] dark:text-[#a5a5a8]">快捷键</h3>
      <div className="overflow-hidden rounded-[14px] bg-[#f1f1f2] dark:bg-white/[0.06]">
        <label className="flex h-[53px] items-center justify-between gap-4 px-4 text-[15px]">
          <span>快速访问</span>
          <select value={prefs.hotKey} onChange={(event) => postNative({ type: "prefs.set", key: "hotKey", value: event.target.value })}
            className="bg-transparent text-end text-[14px] text-[#111112] outline-none dark:text-[#f2f2f4]">
            {prefs.hotKeys.map(({ id, title }) => <option key={id} value={id}>{title}</option>)}
          </select>
        </label>
      </div>
      {prefs.hotKeyState === "conflict" && <p className="mt-1 px-1 text-[13px] text-[#b25a00] dark:text-[#ffb45c]">这个组合已被其他应用占用，请换一个。</p>}
    </section>
  );
}
