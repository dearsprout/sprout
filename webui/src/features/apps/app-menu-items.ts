import type { GlyphName } from "@/components/ui/glyph";
import type { Session } from "@/client/api";
import { useLibraryOnlyApps } from "./library-only";
import { appActionGlyph, appActions, appActionTitle, useAppActions } from "./app-actions";
import { useAppKind, useAppPin } from "./app-menu";

export type AppMenuItem = { icon: GlyphName; label: string; action: () => void; destructive?: boolean; opens?: boolean };

/**
 * The menu of an app where apps are listed (iOS `libraryEntryActions`): 重命名, 置顶 right under it, 下载 for a static
 * page, 移入资源 or 移到侧栏, and a red 删除. `opens` marks what goes on in a dialog.
 */
export function useAppMenuItems(app: Pick<Session, "id" | "title">): AppMenuItem[] {
  const kind = useAppKind(app.id);
  const libraryOnly = useLibraryOnlyApps().has(app.id);
  const { pinned, toggle } = useAppPin(app.id);
  const run = useAppActions();
  const items: AppMenuItem[] = [];
  for (const action of appActions(kind, libraryOnly)) {
    items.push({ icon: appActionGlyph[action], label: appActionTitle[action], destructive: action === "delete",
      opens: action === "rename" || action === "delete", action: () => run(action, { id: app.id, title: app.title }) });
    if (action === "rename") items.push({ icon: pinned ? "pin.slash" : "pin", label: pinned ? "取消置顶" : "置顶", action: toggle });
  }
  return items;
}
