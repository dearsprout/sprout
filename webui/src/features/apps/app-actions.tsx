import { createContext, useCallback, useContext, useRef, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { APIError, ConnectionError, api } from "@/client/api";
import type { Session } from "@/client/api";
import { AlertCard } from "@/components/ui/alert-card";
import type { GlyphName } from "@/components/ui/glyph";
import { Input } from "@/components/ui/input";
import { useToast } from "@/components/ui/toast";
import { canDownload } from "@/lib/download-file";
import { setLibraryOnly } from "./library-only";
import { downloadStaticApp } from "./app-menu";
import type { AppMenuKind } from "./app-menu";
import { term } from "@/lib/skin-theme";

/** iOS `AppAction`: one menu for an app inside the app and in the library. */
export type AppAction = "rename" | "download" | "library" | "sidebar" | "delete";

export const appActionTitle: Record<AppAction, string> = {
  rename: "重命名", get download() { return canDownload() ? "下载" : "分享"; }, get library() { return `移入${term.library}`; }, sidebar: "移到侧栏", delete: "删除",
};

export const appActionGlyph: Record<AppAction, GlyphName> = {
  rename: "edit", get download(): GlyphName { return canDownload() ? "download" : "share"; }, library: "library.move", sidebar: "sidebar.move", delete: "trash",
};

/**
 * Static page 重命名、下载、移入资源、删除; other apps drop 下载. An app already moved into the library offers
 * 移到侧栏 instead.
 */
export function appActions(kind: AppMenuKind | undefined, libraryOnly: boolean) {
  const actions: AppAction[] = ["rename"];
  if (kind === "static") actions.push("download");
  actions.push(libraryOnly ? "sidebar" : "library", "delete");
  return actions;
}

export type AppTarget = { id: string; title: string };
type Run = (action: AppAction, app: AppTarget) => void;

const AppActionsContext = createContext<Run | undefined>(undefined);

/** Runs an app menu action. Without a provider (tests, embedded surfaces) nothing happens. */
export function useAppActions(): Run {
  return useContext(AppActionsContext) ?? noop;
}

function noop() { /* No provider. */ }

const nameLength = (name: string) => Array.from(name).length;

/** iOS `AppActionHost.failure`: 409 carries the service's own reason; 400 means the name was refused. */
export function appFailure(error: unknown, action: string) {
  if (error instanceof APIError) {
    if (error.status === 400) return "名称不可用，请输入 1 到 120 个字符。";
    if (error.status === 404) return `${term.app}不存在或已删除。`;
    if (error.status === 409) return error.structured && error.message && !error.message.startsWith("请求失败（") ? error.message : `${term.app}正在使用，暂时无法${action}。`;
  }
  if (error instanceof ConnectionError) return `网络连接失败，${term.app}未能${action}。`;
  return `${term.app}未能${action}，请稍后重试。`;
}

/**
 * The dialogs, alerts and toast behind every app menu. `complete` receives the renamed app, or nothing when the
 * app is gone; the app then updates its list and leaves a deleted app.
 */
export function AppActionsProvider({ sessions, complete, children }: {
  sessions: readonly Session[];
  complete: (id: string, next?: Session) => void;
  children: ReactNode;
}) {
  const [renaming, setRenaming] = useState<AppTarget>();
  const [name, setName] = useState("");
  const [deleting, setDeleting] = useState<AppTarget>();
  const [failure, setFailure] = useState("");
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const pending = useRef(false);
  const latest = useRef(sessions);
  latest.current = sessions;

  const run = useCallback<Run>((action, app) => {
    const title = latest.current.find((item) => item.id === app.id)?.title || app.title;
    switch (action) {
      case "rename":
        setName(title);
        setRenaming({ id: app.id, title });
        break;
      case "download":
        void downloadStaticApp(app.id).then((ok) => { if (!ok) setFailure(`${term.app}文件未能取得，请稍后重试。`); });
        break;
      case "library":
      case "sidebar":
        setLibraryOnly(app.id, action === "library");
        toast.show(action === "library" ? `已移入${term.library}` : "已移到侧栏");
        break;
      case "delete":
        setDeleting({ id: app.id, title });
        break;
    }
  }, []);

  async function rename(event: FormEvent) {
    event.preventDefault();
    if (!renaming || pending.current) return;
    const next = name.trim();
    const app = renaming;
    setRenaming(undefined);
    if (nameLength(next) < 1 || nameLength(next) > 120) { setFailure(`${term.app}名称需要 1 到 120 个字符。`); return; }
    if (next === app.title) return;
    pending.current = true;
    setBusy(true);
    try {
      complete(app.id, await api.changeSideChat(app.id, { title: next }));
    } catch (error) {
      setFailure(appFailure(error, "重命名"));
    } finally {
      pending.current = false;
      setBusy(false);
    }
  }

  async function remove() {
    if (!deleting || pending.current) return;
    const app = deleting;
    pending.current = true;
    setBusy(true);
    try {
      await api.deleteSideChat(app.id);
      setDeleting(undefined);
      complete(app.id);
    } catch (error) {
      setDeleting(undefined);
      // Already gone elsewhere: treat it as deleted, as iOS does.
      if (error instanceof APIError && error.status === 404) complete(app.id);
      else setFailure(appFailure(error, "删除"));
    } finally {
      pending.current = false;
      setBusy(false);
    }
  }

  return <AppActionsContext.Provider value={run}>
    {children}
    {renaming && <AlertCard title={`重命名${term.app}`} close={() => setRenaming(undefined)} action={{ label: "保存", disabled: busy }} submit={(event) => void rename(event)}>
      <Input aria-label={`${term.app}名称`} placeholder={`${term.app}名称`} autoFocus value={name} onChange={(event) => setName(event.target.value)} />
    </AlertCard>}
    {deleting && <AlertCard title={`删除${term.app}？`} message={`这个${term.app}的页面、数据和文件将被永久移除。`} close={() => setDeleting(undefined)} locked={busy}
      action={{ label: busy ? "正在删除…" : "删除", danger: true }} submit={() => void remove()} />}
    {failure && <AlertCard title="操作未完成" message={failure} close={() => setFailure("")} />}
    {toast.view}
  </AppActionsContext.Provider>;
}

