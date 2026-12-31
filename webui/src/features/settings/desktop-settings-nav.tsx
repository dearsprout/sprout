import { Bell, CircleHelp, Folder, Globe, LayoutGrid, Lock, Paintbrush, Settings, ShieldCheck, SlidersHorizontal } from "@/components/ui/icons";
import { PhoneIcon } from "@/components/ui/phone-icon";
import type { LucideIcon } from "lucide-react";
import type { SettingsTab } from "@/features/settings/settings";
import { cn } from "@/lib/utils";
import { nativeShell } from "@/lib/native-shell";

type NavItem = { id: SettingsTab; label: string; icon: LucideIcon; native?: boolean };

/**
 * Left column of the desktop settings sheet, grouped like iOS PreferencesScreen:
 * 服务配置 (+ 通用 on Mac) · 连接器 / 权限 / 文件访问权限 · 通知 / 外观 / 浏览器 / 声音 · 数据控制 / 帮助与支持.
 */
const groups: NavItem[][] = [
  [
    { id: "connection", label: "服务配置", icon: SlidersHorizontal },
    { id: "root", label: "通用", icon: Settings, native: true },
  ],
  [
    { id: "connections", label: "连接器", icon: LayoutGrid },
    { id: "permissions", label: "权限", icon: ShieldCheck },
    { id: "files", label: "文件访问权限", icon: Folder, native: true },
  ],
  [
    { id: "followups", label: "通知", icon: Bell },
    { id: "appearance", label: "外观", icon: Paintbrush },
    { id: "browser", label: "浏览器", icon: Globe },
    { id: "voice", label: "声音", icon: PhoneIcon as LucideIcon },
  ],
  [
    { id: "traffic", label: "数据控制", icon: Lock },
    { id: "support", label: "帮助与支持", icon: CircleHelp },
  ],
];

// Sub-pages keep their parent selected in the list.
const parents: Partial<Record<SettingsTab, SettingsTab>> = {
  connector: "connections",
  permissionInventory: "permissions",
  channel: "channels",
  persona: "voice",
  serviceModels: "connection",
  runtimes: "connection",
  modelRole: "connection",
  modelAccount: "connection",
  newModelAccount: "connection",
  model: "connection",
  skins: "appearance",
};

export function DesktopSettingsNav({ current, open }: { current: SettingsTab; open: (page: SettingsTab) => void }) {
  const selected = parents[current] ?? current;
  const visibleGroups = groups
    .map((group) => group.filter((item) => !item.native || nativeShell))
    .filter((group) => group.length > 0);
  return (
    // Desktop: 设置 in 18/26 semibold 17 pt from the top and 24 pt in; rows 32 pt high, 36 pt apart,
    // from 61 pt; the selected row is #EFEFEF; a hairline on the right.
    <nav aria-label="设置分类" data-testid="desktop-settings-nav" className="flex w-[225px] shrink-0 flex-col border-e-[0.5px] border-border px-3 pt-[17px] pb-3">
      <p aria-hidden="true" className="px-3 pb-[18px] text-xl font-semibold">设置</p>
      <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto overscroll-contain">
        {visibleGroups.map((group, groupIndex) => (
          <div key={group[0].id} className="flex flex-col gap-2">
            {groupIndex > 0 && <div aria-hidden="true" className="mx-3 h-px bg-border" />}
            <ul className="flex flex-col gap-1">
              {group.map(({ id, label, icon: Icon }) => (
                <li key={id}>
                  <button type="button" onClick={() => open(id)} aria-current={selected === id ? "page" : undefined} data-settings-row={id}
                    className={cn("flex h-control w-full items-center gap-2 rounded-lg px-3 text-start text-base outline-none",
                      "hover:bg-black/[0.03] focus-visible:ring-2 focus-visible:ring-ring/60 dark:hover:bg-white/5",
                      "aria-[current=page]:bg-secondary")}>
                    <Icon aria-hidden="true" className="size-icon shrink-0" strokeWidth={1.65} />
                    <span className="min-w-0 truncate">{label}</span>
                  </button>
                </li>
              ))}
            </ul>
          </div>
        ))}
      </div>
    </nav>
  );
}
