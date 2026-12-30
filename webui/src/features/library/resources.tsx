import { File } from "lucide-react";
import { Check, EllipsisVertical, Folder, Images, Pin, Search } from "@/components/ui/icons";
import type { LucideIcon } from "lucide-react";
import { ContextMenu, DropdownMenu, Popover, Tabs } from "radix-ui";
import { Fragment, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { KeyboardEvent, ReactElement, ReactNode } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api } from "@/client/api";
import type { Artifact, FileEntry, Session } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { PromptSheet } from "@/components/ui/form-sheet";
import { Glyph } from "@/components/ui/glyph";
import type { GlyphName } from "@/components/ui/glyph";
import { ImageHero } from "@/components/ui/image-hero";
import { PressMenu, pressMenuDestructive, pressMenuPanel, pressMenuRow } from "@/components/ui/press-menu";
import { glassPress, glassSurface } from "@/components/ui/glass";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { cn } from "@/lib/utils";
import { canDownload, downloadFile, shareFile } from "@/lib/download-file";
import { MediaViewer } from "./media-viewer";
import { copyImage, DeleteMediaDialog, MediaContextMenu } from "./media-actions";
import type { MediaActions } from "./media-actions";
import type { ItemPreview } from "./file-detail";
import { previewArtifact } from "./file-detail";
import { useArtifacts } from "./use-artifacts";
import { VideoThumbnail } from "./video-thumbnail";
import { tapHaptic } from "@/lib/haptics";
import { onPinsChanged, setPinned, appPinKey } from "@/features/apps/app-menu";
import { KeptPicture } from "@/components/ui/kept-picture";
import { useToast } from "@/components/ui/toast";
import { useAppCover } from "@/features/apps/app-cover";
import { AppIcon } from "@/features/apps/app-icon";
import { useAppMenuItems } from "@/features/apps/app-menu-items";
import { term } from "@/lib/skin-theme";

const layoutOptions = { list: "显示为列表", grid: "以网格显示" } as const;
const sortOptions = { opened: "上次打开", modified: "上次修改", title: "标题" } as const;
type Layout = keyof typeof layoutOptions;
type Sort = keyof typeof sortOptions;
type Category = "files" | "media";
type ListedFile = FileEntry & { artifact?: Artifact };

const layoutKey = "sprout.library.layout.v1";
const sortKey = "sprout.library.sort.v1";
const historyKey = "sprout.library.opened.v1";
const pinPrefix = "sprout.library.pins.v1:";
// Local display names (iOS FilePreferences.aliases), keyed like pins so they stay per session and item.
const aliasPrefix = "sprout.library.alias.v1:";
const tabTrigger = cn(glassPress, "relative grid min-h-9 place-items-center rounded-full px-2 text-sm font-semibold focus-visible:outline-2 focus-visible:outline-offset-2");

function readLocal<T>(key: string, read: (value: string | null) => T, fallback: T): T {
  try { return read(localStorage.getItem(key)); } catch { return fallback; }
}

function saveLocal(key: string, value: string) {
  try { localStorage.setItem(key, value); } catch { /* Continue with this tab's preferences. */ }
}

function loadOpened(): Record<string, number> {
  return readLocal(historyKey, (value) => {
    const data: unknown = value ? JSON.parse(value) : null;
    if (!data || typeof data !== "object" || Array.isArray(data)) return {};
    return Object.fromEntries(Object.entries(data).filter(([, time]) => typeof time === "number" && Number.isFinite(time)));
  }, {});
}

function loadAliases() {
  const aliases = new Map<string, string>();
  try {
    for (let index = 0; index < localStorage.length; index++) {
      const name = localStorage.key(index);
      const value = name?.startsWith(aliasPrefix) ? localStorage.getItem(name) : null;
      if (name && value) aliases.set(name.slice(aliasPrefix.length), value);
    }
  } catch { /* Storage may be unavailable in this browser. */ }
  return aliases;
}

function loadPins() {
  const pins = new Set<string>();
  try {
    for (let index = 0; index < localStorage.length; index++) {
      const name = localStorage.key(index);
      if (name?.startsWith(pinPrefix) && localStorage.getItem(name) === "1") pins.add(name);
    }
  } catch { /* Storage may be unavailable in this browser. */ }
  return pins;
}

/** Apps listed with the files, as on iOS. The same session ID opens them from chat, sidebar and library. */
export type LibraryApps = { list: Session[]; open: (id: string, trigger: HTMLElement) => void; openChat: (id: string) => void };

function filePinKey(sessionID: string, file: ListedFile) {
  return pinPrefix + JSON.stringify([sessionID, file.artifact ? "artifact" : "legacy-path", file.artifact?.id ?? file.path]);
}

export function useResourceLibrary() {
  const [category, setCategory] = useState<Category>("files");
  const [layout, setLayout] = useState<Layout>(() => readLocal(layoutKey, (value) => value === "grid" ? "grid" : "list", "list"));
  const [sort, setSort] = useState<Sort>(() => readLocal(sortKey,
    (value) => value === "modified" || value === "title" ? value : "opened", "opened"));
  const [pins, setPins] = useState(loadPins);
  const [aliases, setAliases] = useState(loadAliases);
  const [systemFiles, setSystemFiles] = useState(false);
  const [openedPreview, setOpenedPreview] = useState<{ item: ItemPreview; pinKey?: string }>();
  const preview = openedPreview?.item;
  const pinKey = openedPreview?.pinKey;
  const fileTrigger = useRef<HTMLElement>(null);
  const restoreTrigger = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    if (!preview) {
      restoreTrigger.current?.focus({ preventScroll: true });
      restoreTrigger.current = null;
    }
  }, [preview]);
  useEffect(() => {
    const sync = (event: StorageEvent) => {
      if (event.key === null || event.key.startsWith(pinPrefix)) setPins(loadPins());
      if (event.key === null || event.key.startsWith(aliasPrefix)) setAliases(loadAliases());
    };
    window.addEventListener("storage", sync);
    // An app pinned from its chat card changes the same key in this page.
    const offPins = onPinsChanged(() => setPins(loadPins()));
    return () => { window.removeEventListener("storage", sync); offPins(); };
  }, []);

  function togglePin(key: string) {
    const pin = !pins.has(key);
    setPinned(key, pin)
    setPins((current) => {
      const next = new Set(current);
      if (pin) next.add(key);
      else next.delete(key);
      return next;
    });
  }

  /** Saves a display name on this device only; the file itself is not renamed (as iOS). */
  function rename(pinKey: string, name: string) {
    const key = pinKey.slice(pinPrefix.length);
    saveLocal(aliasPrefix + key, name);
    setAliases((current) => new Map(current).set(key, name));
  }

  return {
    category, setCategory, layout, sort, preview, pins, togglePin, rename,
    /** “系统文件”: the instance's file root (sprout.fs.v1), shared by every session. */
    systemFiles, openSystemFiles: () => setSystemFiles(true), closeSystemFiles: () => setSystemFiles(false),
    alias: (pinKey: string) => aliases.get(pinKey.slice(pinPrefix.length)),
    previewKey: pinKey ?? preview?.name,
    previewPin: pinKey ? { pinned: pins.has(pinKey), toggle: () => togglePin(pinKey) } : undefined,
    openPreview(item: ItemPreview, trigger?: HTMLElement, pinKey?: string) {
      fileTrigger.current = trigger ?? null;
      setOpenedPreview({ item, pinKey });
    },
    closePreview(restoreFocus = true) {
      restoreTrigger.current = restoreFocus ? fileTrigger.current : null;
      fileTrigger.current = null;
      setOpenedPreview(undefined);
    },
    changeLayout(next: Layout) { setLayout(next); saveLocal(layoutKey, next); },
    changeSort(next: Sort) { setSort(next); saveLocal(sortKey, next); },
  };
}

type LibraryView = ReturnType<typeof useResourceLibrary>;

function menuKeys(event: KeyboardEvent<HTMLElement>) {
  if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
  const items = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>("button:not(:disabled)"));
  const previous = items.indexOf(document.activeElement as HTMLButtonElement);
  const index = event.key === "Home" ? 0 : event.key === "End" ? items.length - 1
    : event.key === "ArrowDown" ? (previous + 1) % items.length
    : previous < 1 ? items.length - 1 : previous - 1;
  event.preventDefault();
  items[index]?.focus();
}

export function ResourceLibraryOptions({ view, close, systemFiles = true }: {
  view: LibraryView; close: () => void;
  /** The desktop library reaches 系统文件 from its sidebar, so its 排序 menu leaves it out. */
  systemFiles?: boolean;
}) {
  const menu = useRef<HTMLDivElement>(null);
  useEffect(() => { menu.current?.querySelector("button")?.focus(); }, []);
  const row = "flex min-h-11 w-full items-center gap-3 rounded-xl px-3 text-start text-sm hover:bg-stone-100 dark:hover:bg-[#2c2c2e] focus-visible:bg-stone-100 dark:focus-visible:bg-[#2c2c2e] focus-visible:outline-none";
  return (
    <div ref={menu} role="menu" aria-label={`${term.library}选项`} onKeyDown={menuKeys}>
      {view.category === "files" && (
        <>
          <div role="group" aria-label="文件布局">
            {(Object.keys(layoutOptions) as Layout[]).map((option) => (
              <button key={option} type="button" role="menuitemradio" aria-checked={view.layout === option} className={row}
                onClick={() => { view.changeLayout(option); close(); }}>
                <Check aria-hidden="true" className={cn("size-4", view.layout !== option && "invisible")} />{layoutOptions[option]}
              </button>
            ))}
          </div>
          <div role="separator" className="mx-3 my-1 h-px bg-stone-200 dark:bg-[#3a3a3a]" />
          <div role="group" aria-label="文件排序">
            {(Object.keys(sortOptions) as Sort[]).map((option) => (
              <button key={option} type="button" role="menuitemradio" aria-checked={view.sort === option} className={row}
                onClick={() => { view.changeSort(option); close(); }}>
                <Check aria-hidden="true" className={cn("size-4", view.sort !== option && "invisible")} />{sortOptions[option]}
              </button>
            ))}
          </div>
          {systemFiles && <div role="separator" className="mx-3 my-1 h-px bg-stone-200 dark:bg-[#3a3a3a]" />}
        </>
      )}
      {systemFiles && <button type="button" role="menuitem" className={row} onClick={() => { view.closePreview(false); view.openSystemFiles(); close(); }}>
        <Folder aria-hidden="true" className="size-4" />系统文件
      </button>}
    </div>
  );
}

export function ResourceLibrary({ sessionID, query, view, desktop, apps, hideTabs = false }: {
  sessionID?: string; query?: string; view: LibraryView; desktop?: boolean; apps?: LibraryApps;
  /** The desktop library chooses 文档 / 图片和视频 from its own sidebar and draws its own options button. */
  hideTabs?: boolean;
}) {
  const [menu, setMenu] = useState(false);
  const catalog = useArtifacts(sessionID, !desktop);
  const artifacts = catalog.artifacts ?? [];
  // One media grid in catalog order, like iOS `remoteMediaGrid`.
  const media = artifacts.filter((item) => item.status === "ready" && (item.mediaType.startsWith("image/") || item.mediaType === "video/mp4"));
  const documents: ListedFile[] = ([] as ListedFile[]).concat(artifacts
    .filter((item) => item.status === "ready" && !item.mediaType.startsWith("image/") && item.mediaType !== "video/mp4")
    .map((artifact) => ({ path: artifact.path, size: artifact.size, modifiedAt: artifact.modifiedAt, artifact })));
  const hasSnapshot = Boolean(catalog.artifacts);
  const loading = catalog.loading || (catalog.reading && !hasSnapshot);

  function openArtifact(artifact: Artifact, trigger: HTMLElement, pinKey?: string) {
    if (!sessionID) return;
    view.openPreview(previewArtifact(sessionID, artifact, async () => {
      await api.deleteArtifact(sessionID, artifact.id);
      catalog.reload();
    }), trigger, pinKey);
  }
  return (
    <Tabs.Root value={view.category} className="flex min-w-0 flex-col gap-4"
      onValueChange={(value) => view.setCategory(value === "media" ? "media" : "files")}>
      <div className={cn("flex items-center gap-1", hideTabs && "hidden")}>
        <Tabs.List aria-label={`${term.library}分类`} className={cn(glassSurface, "relative grid min-h-12 min-w-0 flex-1 grid-cols-2 bg-white p-1.5 dark:bg-[#323232]")}>
          <span aria-hidden="true" className={cn("pointer-events-none absolute inset-y-1.5 start-1.5 w-[calc(50%-6px)] rounded-full bg-[#ececec] dark:bg-[#3b3b3b] motion-safe:transition-transform motion-safe:duration-[330ms]",
            view.category === "media" && "translate-x-full")} />
          <Tabs.Trigger value="files" className={tabTrigger}>文件</Tabs.Trigger>
          <Tabs.Trigger value="media" className={tabTrigger}>媒体</Tabs.Trigger>
        </Tabs.List>
        {desktop && (
          <Popover.Root open={menu} onOpenChange={setMenu}>
            <Popover.Trigger asChild>
              <Button type="button" variant="glass" size="icon" aria-label="更多选项" title="更多选项" onPointerDown={tapHaptic}
                className="p-0 text-[#111112] dark:text-[#f4f4f4]">
                <Glyph name="more" size={26} />
              </Button>
            </Popover.Trigger>
            <Popover.Portal>
              <Popover.Content align="end" sideOffset={8} aria-label={`${term.library}选项`} className="sprout-menu z-40 w-56 rounded-[22px] border border-black/10 dark:border-white/14 bg-white/95 dark:bg-[#262626]/95 p-1.5 shadow-xl backdrop-blur-lg">
                <ResourceLibraryOptions view={view} close={() => setMenu(false)} />
              </Popover.Content>
            </Popover.Portal>
          </Popover.Root>
        )}
      </div>
      {catalog.error && <div className="flex flex-col items-start gap-1.5" data-testid="library-read-error">
        <p role="status" className="text-[13px] text-[#676c6c] dark:text-[#adadad]" title={catalog.error}>
          {hasSnapshot && artifacts.length ? "资源目录未能更新，当前显示上次读取的内容。" : "无法读取资源目录。"}
        </p>
        <Button type="button" variant="outline" size="sm" className="rounded-full" disabled={catalog.reading} onClick={catalog.retry}>重试</Button>
      </div>}
      <Tabs.Content value="files" className="min-w-0 outline-none">
        {view.category === "files" && (sessionID ? <ResourceFiles key={sessionID} sessionID={sessionID} query={query} apps={apps}
          files={documents} loading={loading} hideEmpty={Boolean(catalog.error)} layout={view.layout} sort={view.sort} pins={view.pins} desktop={desktop}
          togglePin={view.togglePin} alias={view.alias} rename={view.rename} openPreview={view.openPreview} openArtifact={openArtifact} /> :
          <p className="text-sm text-stone-600 dark:text-[#adadad]">先选择会话，以查看它的工作区文件。</p>)}
      </Tabs.Content>
      <Tabs.Content value="media" className="min-w-0 outline-none">
        {view.category === "media" && <div className="flex min-w-0 flex-col gap-4">
          {loading && !media.length && <Loading page label="正在加载媒体" />}
          {sessionID && media.length > 0 && <RemoteMedia sessionID={sessionID} media={media} desktop={desktop} openArtifact={openArtifact} reload={catalog.reload} />}
          {!media.length && !loading && hasSnapshot && !catalog.error
            && (desktop ? <DesktopEmpty icon={Images} title="还没有媒体" /> : <LibraryEmptyState icon={Images} detail="你创建的图片或视频会显示在这里。" />)}
        </div>}
      </Tabs.Content>
    </Tabs.Root>
  );
}

/** iOS `LibraryEmptyState`: symbol, “这里还是空的” and what will appear here. */
function LibraryEmptyState({ icon: Icon, detail }: { icon: LucideIcon; detail: string }) {
  return <div className="flex min-h-[max(190px,calc(100dvh-360px))] flex-col items-center justify-center text-center text-[#101010]/65 dark:text-[#f4f4f4]/65">
    <Icon aria-hidden="true" className="mb-3.5 size-8 text-[#676c6c] dark:text-[#adadad]" strokeWidth={1.6} />
    <p className="text-[17px] font-semibold">这里还是空的</p>
    <p className="pt-1.5 text-[15px]">{detail}</p>
  </div>;
}

/** Desktop: the same centred icon-and-line empty state as 应用. */
function DesktopEmpty({ icon: Icon, title }: { icon: LucideIcon; title: string }) {
  return <div className="flex min-h-[max(240px,calc(100dvh-132px))] flex-col items-center justify-center gap-1.5 pt-[11px] text-center">
    <Icon aria-hidden="true" className="size-[26px] text-[#686a6d] dark:text-[#adadad]" strokeWidth={1.6} />
    <p className="text-[15px] leading-[18px] font-medium text-[#111112] dark:text-[#f4f4f4]">{title}</p>
  </div>;
}

/** As many media tiles as the desktop page has room for; phones have three. */
const mediaGrid = (desktop?: boolean) => cn("grid", desktop ? "grid-cols-[repeat(auto-fill,minmax(min(100%,168px),1fr))] gap-2" : "grid-cols-3 gap-[9px]");

type Entry = { key: string; title: string; kind: string; time: number; pinned: boolean }
  & ({ app: Session; file?: undefined } | { file: ListedFile; app?: undefined });

function ResourceFiles({ sessionID, query = "", files, apps, loading, hideEmpty, layout, sort, pins, desktop = false, togglePin, alias, rename, openPreview, openArtifact }: {
  sessionID: string; query?: string; layout: Layout; sort: Sort; desktop?: boolean; apps?: LibraryApps;
  files: ListedFile[]; loading: boolean; hideEmpty: boolean; pins: ReadonlySet<string>;
  togglePin: (key: string) => void; alias: (key: string) => string | undefined; rename: (key: string, name: string) => void;
  openPreview: (item: ItemPreview, trigger: HTMLElement, pinKey: string) => void;
  openArtifact: (artifact: Artifact, trigger: HTMLElement, pinKey: string) => void;
}) {
  const [downloading, setDownloading] = useState(false);
  const [error, setError] = useState("");
  const [opened, setOpened] = useState(loadOpened);
  const [renaming, setRenaming] = useState<{ key: string; title: string; trigger: HTMLElement | null }>();
  const needle = query.trim().toLocaleLowerCase();
  const fileKey = (name: string) => JSON.stringify([sessionID, name]);
  const fileTime = (item: FileEntry) => sort === "opened" ? opened[fileKey(item.path)] ?? 0
    : sort === "modified" ? Date.parse(item.modifiedAt ?? "") || 0 : 0;
  const appKey = (id: string) => JSON.stringify(["app", id]);
  const appEntries: Entry[] = (apps?.list ?? []).filter((app) => app.kind === "app" && !app.archived
    && (app.title || `未命名${term.app}`).toLocaleLowerCase().includes(needle)).map((app) => {
    const key = appPinKey(app.id);
    const time = sort === "opened" ? opened[appKey(app.id)] ?? 0 : sort === "modified" ? Date.parse(app.updatedAt ?? "") || 0 : 0;
    return { app, key, pinned: pins.has(key), time, title: app.title || `未命名${term.app}`, kind: term.app };
  });
  const visible: Entry[] = [...appEntries, ...files.filter((item) => item.path.toLocaleLowerCase().includes(needle)).map((file) => {
    const key = filePinKey(sessionID, file);
    const name = file.path.split("/").at(-1) || file.path;
    const extension = /\.([^./]+)$/.exec(name)?.[1];
    return { file, key, pinned: pins.has(key), time: fileTime(file), title: alias(key) ?? name, kind: extension ? extension.toUpperCase() : "文件" };
  })].sort((a, b) => Number(b.pinned) - Number(a.pinned) || b.time - a.time
    || a.title.localeCompare(b.title, undefined, { numeric: true }));

  function openApp(id: string, trigger: HTMLElement) {
    saveLocal(historyKey, JSON.stringify({ ...loadOpened(), [appKey(id)]: Date.now() }));
    apps?.open(id, trigger);
  }

  useEffect(() => {
    if (sort === "opened") setOpened(loadOpened());
  }, [sort]);

  function openFile(file: ListedFile, trigger: HTMLElement, pinKey: string) {
    // Keep the current rows in place while returning from a document.
    saveLocal(historyKey, JSON.stringify({ ...loadOpened(), [fileKey(file.path)]: Date.now() }));
    if (file.artifact) openArtifact(file.artifact, trigger, pinKey);
    else openPreview({ name: file.path, remoteURL: api.fileURL(sessionID, file.path) }, trigger, pinKey);
  }

  async function downloadSource(url: string, name: string) {
    if (downloading) return;
    setDownloading(true);
    setError("");
    try {
      const response = await fetch(url);
      if (!response.ok) {
        const result: { error?: string } | null = await response.json().catch(() => null);
        throw new Error(result?.error || "无法下载文件。");
      }
      downloadFile(await response.blob(), name.split("/").at(-1) || "sprout-file");
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setDownloading(false);
    }
  }

  const grid = layout === "grid";
  // The desktop 文档: 48 pt rows with a grey tile, the name and its type, and the ellipsis on hover.
  const tableRows = desktop && !grid;
  const fileItems = (entry: Entry & { file: ListedFile }): EntryAction[] => [
    { icon: "edit", label: "重命名", action: (trigger) => setRenaming({ key: entry.key, title: entry.title, trigger }), opens: true },
    { icon: entry.pinned ? "pin.slash" : "pin", label: entry.pinned ? "取消置顶" : "置顶", action: () => togglePin(entry.key) },
    // iOS shares from the opened file; the preview's own menu carries share, download and the rest.
    { icon: "share", label: "分享", action: (trigger) => openFile(entry.file, trigger, entry.key), opens: true },
    ...canDownload() ? [{ icon: "download" as const, label: "下载", disabled: downloading, action: () => void downloadSource(entry.file.artifact
      ? api.artifactURL(sessionID, entry.file.artifact.id) : api.fileURL(sessionID, entry.file.path), entry.file.path) }] : [],
  ];
  /** Hands the entry's menu items to `render`; an app looks up its kind and library state first. */
  const withItems = (entry: Entry, render: (items: EntryAction[]) => ReactNode) => entry.app
    ? <AppItems app={entry.app} render={render} />
    : render(fileItems(entry));
  const menuLabel = (entry: Entry) => `${entry.title} 的${entry.app ? term.app : "文件"}选项`;

  return (
    <div className="flex min-w-0 flex-col gap-3">
      {error && <Failure message={error} />}
      {loading && !appEntries.length && !files.length ? <Loading page label="正在加载文件" /> : visible.length ? (
        <ul aria-label="工作区文件" data-layout={layout} className={cn(grid ? desktop ? "grid grid-cols-[repeat(auto-fill,minmax(min(100%,240px),1fr))] gap-5" : "grid grid-cols-2 gap-3.5" : tableRows ? "-mx-2.5 flex flex-col gap-px" : "flex flex-col")}>
          {visible.map((entry) => {
            const open = (trigger: HTMLElement) => entry.app ? openApp(entry.app.id, trigger) : openFile(entry.file, trigger, entry.key);
            const testID = entry.app ? `library-app-${entry.app.id}` : undefined;
            if (tableRows) return <li key={entry.key} data-testid={testID} className="group relative min-w-0">
              <button type="button" onClick={(event) => open(event.currentTarget)} title={entry.file?.path ?? entry.title}
                className="flex h-12 w-full min-w-0 items-center gap-2.5 rounded-[10px] ps-0.5 pe-12 text-start text-[14px] leading-5 text-[#111112] outline-none hover:bg-[#f3f4f5] focus-visible:ring-2 focus-visible:ring-sky-700 dark:text-[#f4f4f4] dark:hover:bg-white/[0.06]">
                <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-[8px] bg-[#ededee] dark:bg-white/10">
                  {entry.app ? <AppIcon appID={entry.app.id} className="size-6" fallback={<DesktopIcon name="folder" size={17} />} />
                    : <DesktopIcon name="document" size={17} />}
                </span>
                <span className="min-w-0 truncate">{entry.title}</span>
                {entry.pinned && <Pin role="img" aria-label="已置顶" className="size-3 shrink-0 text-[#686a6d] dark:text-[#adadad]" />}
                <span className="ms-auto shrink-0 text-[#686a6d] dark:text-[#adadad]">{entry.kind}</span>
              </button>
              <div className="absolute end-1.5 top-1/2 -translate-y-1/2">
                {withItems(entry, (items) => <EntryMenu label={menuLabel(entry)} grid={false} desktop items={items} />)}
              </div>
            </li>;
            const pin = entry.pinned && <Pin role="img" aria-label="已置顶" className="size-3 shrink-0 text-[#676c6c] dark:text-[#adadad]" />;
            // iOS `libraryTile` / `libraryRow`: the long press opens the same menu over the whole tile or row. The
            // grid has no menu button; its title and kind sit in a footer under a hairline.
            return <Fragment key={entry.key}>{withItems(entry, (items) => <EntryContextMenu label={menuLabel(entry)} items={items} grid={grid}>
              <li data-testid={testID} className={cn("group relative min-w-0 select-none [-webkit-touch-callout:none]", !grid && "flex items-center")}>
                <button type="button" onClick={(event) => open(event.currentTarget)} title={entry.file?.path ?? entry.title}
                  className={cn("min-w-0 text-start focus-visible:outline-2 focus-visible:outline-offset-2", grid && desktop
                    ? "flex w-full flex-col overflow-hidden rounded-[16px] border border-black/9 bg-white hover:bg-black/[0.015] dark:border-white/10 dark:bg-white/[0.03]"
                    : grid ? "flex h-[150px] w-full flex-col overflow-hidden rounded-[20px] bg-[#eaeaec] dark:bg-[#1f1f1f]"
                    : "flex min-h-[67px] flex-1 items-center gap-3.5")}>
                  {grid ? <>
                    {/* On the desktop the picture keeps its shape while the columns follow the width. */}
                    <span className={cn("flex min-h-0 w-full flex-col", desktop ? "aspect-[16/10] bg-[#f3f4f5] dark:bg-white/[0.06]" : "flex-1")}>
                      {entry.app ? <AppTilePicture appID={entry.app.id} fallback={<EntryIcon entry={entry} />} />
                        : <span className="grid min-h-0 flex-1 place-items-center"><EntryIcon entry={entry} /></span>}
                    </span>
                    <span aria-hidden="true" className="h-px shrink-0 bg-[#e6e6e6] dark:bg-[#2a2a2a]" />
                    <span className="flex min-w-0 flex-col gap-0.5 px-3 pt-[9px] pb-[11px]">
                      <span className="flex min-w-0 items-center gap-1.5">
                        <MiddleTruncate text={entry.title} className="text-[15px] leading-5 font-medium" />{pin}
                      </span>
                      <span className="truncate text-[12px] leading-4 text-[#676c6c] dark:text-[#adadad]">{entry.kind}</span>
                    </span>
                  </> : <>
                    <EntryIcon entry={entry} />
                    <span className="flex min-w-0 flex-col gap-0.5">
                      <span className="flex min-w-0 max-w-full items-center gap-1.5">
                        <MiddleTruncate text={entry.title} className="text-[17px] font-medium" />{pin}
                      </span>
                      <span className="text-[15px] text-[#676c6c] dark:text-[#adadad]">{entry.kind}</span>
                    </span>
                    {entry.app && <AppRowPicture appID={entry.app.id} />}
                  </>}
                </button>
                {grid && desktop && <div className="absolute end-2 top-2 rounded-full bg-white/85 opacity-0 group-hover:opacity-100 focus-within:opacity-100 has-data-[state=open]:opacity-100 dark:bg-[#2a2a2c]/85">
                  <EntryMenu label={menuLabel(entry)} grid={false} desktop items={items} />
                </div>}
                {!grid && <div className="shrink-0"><EntryMenu label={menuLabel(entry)} grid={false} items={items} /></div>}
              </li>
            </EntryContextMenu>)}</Fragment>;
          })}
        </ul>
      ) : !error && !hideEmpty && (needle ? <p className="flex items-center gap-2 text-sm text-stone-600 dark:text-[#adadad]">
          <Search aria-hidden="true" className="size-4" />未找到文件。</p>
        : !loading && (desktop
          ? <DesktopEmpty icon={Folder} title="还没有文档" />
          : <LibraryEmptyState icon={Folder} detail="助理做好的文档、表格等会放在这里。" />))}
      {renaming && <PromptSheet title="重命名" detail="名称会保存在此设备。" label="文件名" initial={renaming.title} close={() => {
        renaming.trigger?.focus({ preventScroll: true });
        setRenaming(undefined);
      }} confirm={(name) => { rename(renaming.key, name); renaming.trigger?.focus({ preventScroll: true }); setRenaming(undefined); }} />}
    </div>
  );
}

/** iOS `tilePicture`: the top of the app's page; its icon stands in while there is no picture. */
function AppTilePicture({ appID, fallback }: { appID: string; fallback: ReactNode }) {
  const cover = useAppCover(appID);
  return <span className="relative grid min-h-0 flex-1 place-items-center overflow-hidden">
    {cover ? <KeptPicture src={cover} className="absolute inset-0 [&>canvas]:object-top" /> : fallback}
  </span>;
}

/** iOS `appThumbnail`: its place stays reserved, so a late picture does not move the title. */
function AppRowPicture({ appID }: { appID: string }) {
  const cover = useAppCover(appID);
  return <span aria-hidden="true" className="relative ms-auto h-[46px] w-[69px] shrink-0 overflow-hidden rounded-[8px]">
    {cover && <>
      <KeptPicture src={cover} className="absolute inset-0" />
      <span className="absolute inset-0 rounded-[inherit] inset-ring-[0.5px] inset-ring-black/8 dark:inset-ring-white/10" />
    </>}
  </span>;
}

/** iOS `libraryIcon`: the app's icon (a filled folder until it loads); a faint document with its type printed at the bottom for files. */
function EntryIcon({ entry }: { entry: Entry }) {
  return <span aria-hidden="true" className="relative grid h-9 w-[39px] shrink-0 place-items-center text-[#676c6c] dark:text-[#adadad]">
    {entry.app ? <AppIcon appID={entry.app.id} className="size-8" fallback={<Folder className="size-7" fill="currentColor" strokeWidth={1.2} />} />
      : <>
        <File className="size-7 text-[#101010]/20 dark:text-[#f4f4f4]/20" fill="currentColor" strokeWidth={1.2} />
        <span className="absolute inset-x-0 bottom-1.5 truncate px-2 text-center text-[6.5px] leading-none font-semibold">{entry.kind}</span>
      </>}
  </span>;
}

function AppItems({ app, render }: { app: Session; render: (items: EntryAction[]) => ReactNode }) {
  return <>{render(useAppMenuItems(app))}</>;
}

type EntryAction = {
  icon: LucideIcon | GlyphName; label: string; action: (trigger: HTMLElement) => void;
  disabled?: boolean; opens?: boolean; destructive?: boolean;
};

function EntryActionIcon({ icon: Icon }: { icon: EntryAction["icon"] }) {
  return typeof Icon === "string" ? <Glyph name={Icon} size={18} /> : <Icon aria-hidden="true" className="size-4" />;
}

/** The rotated “…” of a list row (iOS `libraryEntryMenu`), drawn at 60% like iOS. */
function EntryMenu({ label, items, grid, desktop = false }: { label: string; items: EntryAction[]; grid: boolean; desktop?: boolean }) {
  const trigger = useRef<HTMLButtonElement>(null);
  const opening = useRef(false);
  return <DropdownMenu.Root>
    <DropdownMenu.Trigger asChild>
      <button ref={trigger} type="button" aria-label={label} title="资源操作"
        className={cn("grid size-11 place-items-center rounded-full", desktop ? "text-[#101010] dark:text-[#f4f4f4]" : "text-[#101010]/60 dark:text-[#f4f4f4]/60", grid && "size-10",
          desktop && "size-8 opacity-0 outline-none group-hover:opacity-100 hover:bg-black/5 focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-sky-700 data-[state=open]:opacity-100")}>
        {desktop ? <DesktopIcon name="ellipsis" size={18} /> : <EllipsisVertical aria-hidden="true" className="size-4" strokeWidth={2.4} />}
      </button>
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={6} aria-label={label} className={pressMenuPanel}
        onCloseAutoFocus={(event) => {
          if (opening.current) event.preventDefault();
          opening.current = false;
        }}>
        {items.map(({ icon, label: text, action, disabled, opens, destructive }) => <DropdownMenu.Item key={text}
          className={cn(pressMenuRow, destructive && pressMenuDestructive)} disabled={disabled}
          onSelect={() => {
            if (!trigger.current) return;
            opening.current = Boolean(opens);
            action(trigger.current);
          }}>
          <EntryActionIcon icon={icon} />{text}
        </DropdownMenu.Item>)}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}

/** The same items on a long press or right click over the whole row or tile. */
function EntryContextMenu({ label, items, grid, children }: { label: string; items: EntryAction[]; grid: boolean; children: ReactElement }) {
  const target = useRef<HTMLElement>(null);
  return <PressMenu label={label} lift={grid ? "tile" : "card"} onPress={(element) => { target.current = element.querySelector("button"); }}
    items={items.map(({ icon, label: text, action, disabled, destructive }) => <ContextMenu.Item key={text}
      className={cn(pressMenuRow, destructive && pressMenuDestructive)} disabled={disabled}
      onSelect={() => { if (target.current) action(target.current); }}>
      <EntryActionIcon icon={icon} />{text}
    </ContextMenu.Item>)}>{children}</PressMenu>;
}

/** One line cut in the middle (iOS `.truncationMode(.middle)`): the end of the name, its extension, stays visible. */
function MiddleTruncate({ text, className }: { text: string; className?: string }) {
  const chars = Array.from(text);
  const keep = chars.length > 12 ? Math.min(8, Math.floor(chars.length / 3)) : 0;
  return <span className={cn("flex min-w-0", className)}>
    <span className="truncate whitespace-pre">{keep ? chars.slice(0, -keep).join("") : text}</span>
    {keep > 0 && <span className="shrink-0 whitespace-pre">{chars.slice(-keep).join("")}</span>}
  </span>;
}

/**
 * The session's pictures and videos (iOS `remoteMediaGrid`). A picture lifts out of its 15 px tile into the image
 * viewer; a video opens in the file view. The desktop opens both in one viewer that turns from one to the next. A long press offers 复制 (pictures), 分享, 下载 and 删除.
 */
function RemoteMedia({ sessionID, media, desktop, openArtifact, reload }: {
  sessionID: string; media: Artifact[]; desktop?: boolean; openArtifact: (artifact: Artifact, trigger: HTMLElement) => void; reload: () => void;
}) {
  const [lifted, setLifted] = useState<{ item: Artifact; source: HTMLElement }>();
  const [deleting, setDeleting] = useState<Artifact>();
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const toast = useToast();
  const content = async (item: Artifact) => {
    const response = await fetch(api.artifactURL(sessionID, item.id), { credentials: "same-origin" });
    if (!response.ok) throw new Error("无法读取文件。");
    return await response.blob();
  };
  const fail = (failure: unknown) => {
    if (lifted) toast.show(errorMessage(failure));
    else setNotice(errorMessage(failure));
  };

  async function remove(item: Artifact) {
    setBusy(true);
    setNotice("");
    try {
      await api.deleteArtifact(sessionID, item.id);
      setDeleting(undefined);
      setLifted(undefined);
      reload();
    } catch (failure) {
      fail(failure);
    } finally {
      setBusy(false);
    }
  }

  const actions = (item: Artifact): MediaActions => ({
    copy: item.mediaType.startsWith("image/") ? () => { setNotice(""); void copyImage(content(item)).then(() => toast.show("已复制到剪贴板"), fail); } : undefined,
    share: () => { setNotice(""); void content(item).then((blob) => shareFile(blob, item.name)).catch(fail); },
    download: () => { setNotice(""); void content(item).then((blob) => downloadFile(blob, item.name), fail); },
    remove: () => { setNotice(""); setDeleting(item); },
  });

  return <>
    {notice && !deleting && <Failure message={notice} />}
    <ul aria-label="当前会话的媒体" className={mediaGrid(desktop)}>
      {media.map((item) => {
        const image = item.mediaType.startsWith("image/");
        return <li key={item.id} data-media={item.id} className="min-w-0">
          <MediaContextMenu actions={actions(item)}>
            <button type="button" aria-label={item.name} title={item.name}
              onClick={(event) => image || desktop ? setLifted({ item, source: event.currentTarget }) : openArtifact(item, event.currentTarget)}
              className="relative block aspect-square w-full overflow-hidden rounded-[15px] bg-[#eaeaec] select-none [-webkit-touch-callout:none] focus-visible:outline-2 focus-visible:outline-offset-2 dark:bg-[#1f1f1f]">
              {image
                ? <img src={api.artifactURL(sessionID, item.id, true)} alt="" loading="lazy" draggable={false} className="size-full object-cover" />
                : <VideoThumbnail thumbnailURL={item.hasThumbnail ? api.artifactURL(sessionID, item.id, true) : undefined} />}
            </button>
          </MediaContextMenu>
        </li>;
      })}
    </ul>
    {lifted && desktop && <MediaViewer sessionID={sessionID} items={media} opened={lifted.item} actions={actions} onClosed={() => setLifted(undefined)} />}
    {lifted && !desktop && <ImageHero src={api.artifactURL(sessionID, lifted.item.id)} thumbnail={api.artifactURL(sessionID, lifted.item.id, true)}
      label={lifted.item.name} source={lifted.source} sourceCorner={15} actions={actions(lifted.item)} onClosed={() => setLifted(undefined)} />}
    {deleting && <DeleteMediaDialog id={deleting.id} busy={busy} error={notice} close={() => setDeleting(undefined)} confirm={() => void remove(deleting)} />}
    {toast.view}
  </>;
}

