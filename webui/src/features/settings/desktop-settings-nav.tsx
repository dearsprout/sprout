import { Bell, CircleHelp, Folder, Globe, LayoutGrid, Lock, Settings, ShieldCheck } from "@/components/ui/icons";
import { PhoneIcon } from "@/components/ui/phone-icon";
import type { LucideIcon } from "lucide-react";
import type { SettingsTab } from "@/features/settings/settings";
import { cn } from "@/lib/utils";
import { nativeShell } from "@/lib/native-shell";

/**
 * Left column of the desktop settings sheet (设置 title, then 通用 · 浏览器 · 连接器 ·
 * 文件访问权限 · 语音 · … · 帮助与支持). 文件访问权限 exists only in the Mac client;
 * 外观 lives in 通用. 技能, 密码和凭证 and 消息渠道 are not listed.
 */
const items: { id: SettingsTab; label: string; icon: LucideIcon; native?: boolean }[] = [
  { id: "root", label: "通用", icon: Settings },
  { id: "browser", label: "浏览器", icon: Globe },
  { id: "connections", label: "连接器", icon: LayoutGrid },
  { id: "files", label: "文件访问权限", icon: Folder, native: true },
  { id: "voice", label: "声音", icon: PhoneIcon as LucideIcon },
  { id: "permissions", label: "权限", icon: ShieldCheck },
  { id: "followups", label: "通知", icon: Bell },
  { id: "traffic", label: "数据控制", icon: Lock },
  { id: "support", label: "帮助与支持", icon: CircleHelp },
];

// Sub-pages keep their parent selected in the list.
const parents: Partial<Record<SettingsTab, SettingsTab>> = {
  connector: "connections", permissionInventory: "permissions", channel: "channels",
  persona: "voice", connection: "root", serviceModels: "root", runtimes: "root", modelRole: "root", modelAccount: "root", newModelAccount: "root", model: "root", appearance: "root", skins: "root",
};

export function DesktopSettingsNav({ current, open }: { current: SettingsTab; open: (page: SettingsTab) => void }) {
  const selected = parents[current] ?? current;
  return (
    // Desktop: 设置 in 18/26 semibold 17 pt from the top and 24 pt in; rows 32 pt high, 36 pt apart,
    // from 61 pt; the selected row is #EFEFEF; a hairline on the right.
    <nav aria-label="设置分类" data-testid="desktop-settings-nav" className="flex w-[225px] shrink-0 flex-col border-e-[0.5px] border-black/10 px-3 pt-[17px] pb-3 dark:border-white/10">
      <p aria-hidden="true" className="px-3 pb-[18px] text-[18px] leading-[26px] font-semibold">设置</p>
      <ul className="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto overscroll-contain">
        {items.filter((item) => !item.native || nativeShell).map(({ id, label, icon: Icon }) => (
          <li key={id}>
            <button type="button" onClick={() => open(id)} aria-current={selected === id ? "page" : undefined} data-settings-row={id}
              className={cn("flex h-8 w-full items-center gap-2 rounded-[8px] px-3 text-start text-[14px] outline-none",
                "hover:bg-black/[0.03] focus-visible:ring-2 focus-visible:ring-sky-700/60 dark:hover:bg-white/5",
                "aria-[current=page]:bg-[#efefef] dark:aria-[current=page]:bg-[#2c2c2e]")}>
              <Icon aria-hidden="true" className="size-[18px] shrink-0" strokeWidth={1.65} />
              <span className="min-w-0 truncate">{label}</span>
            </button>
          </li>
        ))}
      </ul>
    </nav>
  );
}
