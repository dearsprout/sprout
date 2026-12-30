import { ContextMenu, DropdownMenu } from "radix-ui";
import { useRef } from "react";
import type { ReactElement, ReactNode } from "react";
import type { Session } from "@/client/api";
import { desktopMenuDanger, desktopMenuPanel, desktopMenuRow, desktopMenuRule } from "@/components/ui/desktop-menu";
import { Glyph } from "@/components/ui/glyph";
import { cn } from "@/lib/utils";
import { term } from "@/lib/skin-theme";
import { useAppMenuItems } from "./app-menu-items";
import type { AppMenuItem } from "./app-menu-items";

type MenuApp = Pick<Session, "id" | "title">;

/** A right click on something that stands for an app on the desktop opens the app's menu. */
export function AppContextMenu({ app, children }: { app: MenuApp; children: ReactElement }) {
  return <ContextMenu.Root>
    <ContextMenu.Trigger asChild>{children}</ContextMenu.Trigger>
    <ContextMenu.Portal>
      <ContextMenu.Content aria-label={menuLabel(app)} collisionPadding={8} className={desktopMenuPanel}>
        <AppItems app={app} item={(entry) => <ContextMenu.Item key={entry.label} className={rowClass(entry)} onSelect={entry.action}><ItemBody {...entry} /></ContextMenu.Item>} />
      </ContextMenu.Content>
    </ContextMenu.Portal>
  </ContextMenu.Root>;
}

/** The same menu on a “…” button. `chat` adds 打开对话, the conversation kept with the app, and `refreshes` 定时刷新. */
export function AppMenuButton({ app, chat, refreshes, children }: { app: MenuApp; chat?: () => void; refreshes?: () => void; children: ReactElement }) {
  // 定时刷新, 重命名 and 删除 go on in a dialog, which then has the focus.
  const opening = useRef(false);
  return <DropdownMenu.Root>
    <DropdownMenu.Trigger asChild>{children}</DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={6} collisionPadding={8} aria-label={menuLabel(app)} className={desktopMenuPanel}
        onCloseAutoFocus={(event) => { if (opening.current) event.preventDefault(); opening.current = false; }}>
        {chat && <DropdownMenu.Item className={desktopMenuRow} onSelect={() => { opening.current = true; chat(); }}><Glyph name="tab.chat" size={20} />打开对话</DropdownMenu.Item>}
        {refreshes && <DropdownMenu.Item className={desktopMenuRow} onSelect={() => { opening.current = true; refreshes(); }}><Glyph name="timer" size={20} />定时刷新</DropdownMenu.Item>}
        {(chat || refreshes) && <DropdownMenu.Separator className={desktopMenuRule} />}
        <AppItems app={app} item={(entry) => <DropdownMenu.Item key={entry.label} className={rowClass(entry)} onSelect={() => { opening.current = Boolean(entry.opens); entry.action(); }}>
          <ItemBody {...entry} /></DropdownMenu.Item>} />
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}

const menuLabel = (app: MenuApp) => `${app.title} 的${term.app}选项`;
const rowClass = (item: AppMenuItem) => cn(desktopMenuRow, item.destructive && desktopMenuDanger);

function ItemBody({ icon, label }: AppMenuItem) {
  return <><Glyph name={icon} size={20} />{label}</>;
}

/** Mounted with the open menu, so what kind of app it is gets asked only then. */
function AppItems({ app, item }: { app: MenuApp; item: (entry: AppMenuItem) => ReactNode }) {
  return useAppMenuItems(app).map(item);
}
