import { FileText, Folder, Globe, Images } from "@/components/ui/icons";
import { Popover } from "radix-ui";
import { useEffect, useRef, useState } from "react";
import type { Session } from "@/client/api";
import { formatDate } from "@/client/format";
import { Button } from "@/components/ui/button";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { PageHeader, PageScroll } from "@/components/ui/page-header";
import { SplitToggle } from "@/components/ui/split-toggle";
import { cn } from "@/lib/utils";
import { Input } from "@/components/ui/input";
import { sessionGroups, sessionsOfKind } from "@/features/sessions/kinds";
import { KeptPicture } from "@/components/ui/kept-picture";
import { useAppCover } from "@/features/apps/app-cover";
import { AppMenuButton, AppContextMenu } from "@/features/apps/app-desktop-menu";
import { AppIcon } from "@/features/apps/app-icon";
import { ResourceLibrary, ResourceLibraryOptions, useResourceLibrary } from "./resources";
import { FileDetail } from "./file-detail";
import { SystemFiles } from "./system-files";
import { term } from "@/lib/skin-theme";

export type LibrarySection = "apps" | "files";

export function Library({ initial, search, current, sessions, select, create, split, toggleSplit }: {
  initial: LibrarySection;
  search: boolean;
  current?: Session;
  sessions: Session[];
  select: (id: string) => void;
  create: () => void;
  split: boolean;
  toggleSplit: () => void;
}) {
  const [section, setSection] = useState(initial);
  const [query, setQuery] = useState("");
  const resource = useResourceLibrary();
  const searchInput = useRef<HTMLInputElement>(null);
  const canSee = query.trim().toLowerCase();
  const matching = sessions.filter((item) => item.title.toLowerCase().includes(canSee));
  const visible = search || canSee ? matching : sessionsOfKind(matching, "app");

  useEffect(() => {
    if (search) searchInput.current?.focus();
  }, [search]);

  // The desktop library: a sidebar with 搜索, 文件 (应用 · 文档), 媒体 (图片和视频) and 系统文件 at the bottom;
  // the page title on the right with its actions.
  const nav = section === "apps" ? "apps" : resource.category === "media" ? "media" : "docs";
  const titles = { apps: term.app, docs: "文档", media: "图片和视频" } as const;
  function choose(next: "apps" | "docs" | "media") {
    resource.closePreview(false);
    resource.closeSystemFiles();
    if (next === "apps") { setSection("apps"); return; }
    setSection("files");
    resource.setCategory(next === "media" ? "media" : "files");
  }
  // Desktop: 36 pt group labels and rows, 1 pt apart; 媒体 43 pt below 文档; 系统文件 18 pt above the
  // bottom; selection is the shared #F3F4F5 fill.
  // reference `@container/library-shell`: below 900 pt of library (as with the side-by-side chat open) the sidebar folds into
  // the title, which becomes the menu button, and 创建应用 becomes a round + button. Margins are the route header's:
  // 64 pt from a 768 pt window (16 below), the content at most 1152 pt (max-w-6xl) wide.
  const row = "flex h-9 w-full shrink-0 items-center gap-2.5 rounded-[10px] px-2.5 text-start text-[14px] outline-none hover:bg-black/[0.03] focus-visible:ring-2 focus-visible:ring-sky-700/60 dark:hover:bg-white/5 aria-[current=page]:bg-[#f3f4f5] dark:aria-[current=page]:bg-[#28292b]";
  const group = "flex h-9 shrink-0 items-center px-2.5 text-[14px] font-medium text-[#696a6d] dark:text-[#a5a5a8]";
  const actions = <>
      {nav === "apps" && (<>
        <Button type="button" onClick={create} className="hidden h-9 gap-2 rounded-full bg-[#2c5cb9] ps-[14px] pe-[15px] text-[14px] font-medium text-white hover:bg-[#2c5cb9]/90 @min-[900px]/library:inline-flex dark:bg-[#3f74d8]">
          <DesktopIcon name="plus" size={14.5} />创建{term.app}
        </Button>
        <Button type="button" onClick={create} aria-label={`创建${term.app}`} title={`创建${term.app}`} className="size-9 rounded-full bg-[#2c5cb9] p-0 text-white hover:bg-[#2c5cb9]/90 @min-[900px]/library:hidden dark:bg-[#3f74d8]">
          <DesktopIcon name="plus" size={21} />
        </Button>
      </>)}
      {nav !== "apps" && (
        <Popover.Root>
          <Popover.Trigger asChild>
            {/* The desktop 文档: 对应用进行排序 is a 37 × 36 grey circle with decreasing lines. */}
            {nav === "docs"
              ? <Button type="button" variant="quiet" size="icon" aria-label="排序" title="排序" className="h-9 w-[37px] rounded-full bg-[#efefef] text-[#111112] hover:bg-[#e8e8e8] dark:bg-white/10 dark:text-[#f2f2f4] dark:hover:bg-white/15"><DesktopIcon name="sort" size={20} /></Button>
              : <Button type="button" variant="quiet" size="icon" aria-label={`${term.library}选项`} title={`${term.library}选项`} className="size-9 rounded-full bg-[#efefef] text-[#111112] hover:bg-[#e8e8e8] dark:bg-white/10 dark:text-[#f2f2f4] dark:hover:bg-white/15"><DesktopIcon name="ellipsis" size={20} /></Button>}
          </Popover.Trigger>
          <Popover.Portal>
            <Popover.Content align="end" sideOffset={8} aria-label={`${term.library}选项`} className="sprout-menu z-40 w-56 rounded-[16px] border border-black/5 bg-white p-1.5 shadow-[0_4px_12px_#1111121f] dark:border-white/10 dark:bg-[#2a2a2c]">
              <ResourceLibraryOptions view={resource} close={() => undefined} systemFiles={false} />
            </Popover.Content>
          </Popover.Portal>
        </Popover.Root>
      )}
  </>;
  return (
    <div className="@container/library flex min-h-0 min-w-0 flex-1 flex-row motion-safe:animate-[sprout-page-in_120ms_cubic-bezier(.15,1,.4,1)]">
      <nav aria-label={`${term.library}导航`} className="hidden w-60 shrink-0 flex-col gap-px border-e-[0.5px] border-black/10 bg-[#fcfcfc] px-3 pt-3 pb-[18px] @min-[900px]/library:flex dark:border-white/10 dark:bg-[#171717]">
        <div className="relative">
          <Input ref={searchInput} variant="glass" aria-label={`搜索${term.library}`} type="search" value={query}
            onChange={(event) => setQuery(event.target.value)} placeholder="搜索" className="h-9 rounded-full ps-[41px] text-[14px]" />
          {/* Desktop: the search icon (15.5 pt of ink) 15 pt in, the text at 41 pt. */}
          <DesktopIcon name="search" size={17.5} className="pointer-events-none absolute start-[14px] top-1/2 -translate-y-1/2 text-[#696b6e] dark:text-[#adadad]" />
        </div>
        <p className={cn(group, "mt-3")}>文件</p>
        <button type="button" className={row} aria-current={nav === "apps" && !resource.systemFiles ? "page" : undefined} onClick={() => choose("apps")}>
          <Globe aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />{term.app}
        </button>
        <button type="button" className={row} aria-current={nav === "docs" && !resource.systemFiles ? "page" : undefined} onClick={() => choose("docs")}>
          <FileText aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />文档
        </button>
        <p className={cn(group, "mt-[42px]")}>媒体</p>
        <button type="button" className={row} aria-current={nav === "media" && !resource.systemFiles ? "page" : undefined} onClick={() => choose("media")}>
          <Images aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />图片和视频
        </button>
        <div className="flex-1" />
        <button type="button" className={row} aria-current={resource.systemFiles ? "page" : undefined}
          onClick={() => { resource.closePreview(false); setSection("files"); resource.openSystemFiles(); }}>
          <Folder aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />系统文件
        </button>
      </nav>
      <main className="relative min-h-0 min-w-0 flex-1 overflow-hidden bg-[#fcfcfc] dark:bg-[#171717]" aria-label={term.library}>
        {!resource.preview && !resource.systemFiles && <SplitToggle split={split} toggle={toggleSplit} className="absolute start-2 top-3.5 z-20 md:start-5" />}
        <PageScroll inert={Boolean(resource.preview || resource.systemFiles)} className="absolute inset-0 flex flex-col" data-testid="library-scroll">
          <PageHeader gutter="px-4 md:px-[max(4rem,calc((100%-72rem)/2))]" actions={actions}>
              <span className="hidden truncate @min-[900px]/library:inline">{titles[nav]}</span>
              <Popover.Root>
                <Popover.Trigger asChild>
                  <button type="button" aria-label={`${titles[nav]}：切换${term.library}分类`} className="flex min-w-0 items-center gap-1 rounded-[10px] outline-none focus-visible:ring-2 focus-visible:ring-sky-700 @min-[900px]/library:hidden">
                    <span className="truncate">{titles[nav]}</span>
                    <span className="grid size-6 shrink-0 place-items-center text-[#00040996] dark:text-[#adadad]"><DesktopIcon name="chevronDown" size={18} /></span>
                  </button>
                </Popover.Trigger>
                <Popover.Portal>
                  <Popover.Content align="start" sideOffset={6} className="sprout-menu z-50 w-56 rounded-[16px] border border-black/5 bg-white p-1.5 shadow-[0_4px_12px_#1111121f] dark:border-white/10 dark:bg-[#2a2a2c]">
                    <p className={group}>文件</p>
                    {(["apps", "docs"] as const).map((item) => <Popover.Close asChild key={item}><button type="button" className={row} aria-current={nav === item ? "page" : undefined} onClick={() => choose(item)}>{titles[item]}</button></Popover.Close>)}
                    <p className={group}>媒体</p>
                    <Popover.Close asChild><button type="button" className={row} aria-current={nav === "media" ? "page" : undefined} onClick={() => choose("media")}>{titles.media}</button></Popover.Close>
                    <div className="mx-2 my-1 h-px bg-black/10 dark:bg-white/10" />
                    <Popover.Close asChild><button type="button" className={row} onClick={() => { setSection("files"); resource.openSystemFiles(); }}>系统文件</button></Popover.Close>
                  </Popover.Content>
                </Popover.Portal>
              </Popover.Root>
          </PageHeader>
          <div className="w-full px-4 md:px-[max(4rem,calc((100%-72rem)/2))] pt-2 pb-8">
            {section === "files" ? (
              <ResourceLibrary desktop hideTabs view={resource} sessionID={current?.id} query={query} />
            ) : visible.length === 0 ? (
              <div className="flex min-h-[max(240px,calc(100dvh-132px))] flex-col items-center justify-center gap-1.5 pt-[11px] text-center">
                {/* Desktop: the globe (24.5 pt) over the line, centred in the space under the header. */}
                <DesktopIcon name="globe" size={26} className="text-[#686a6d] dark:text-[#adadad]" />
                <p className="text-[15px] leading-[18px] font-medium text-[#111112] dark:text-[#f4f4f4]">{canSee ? `未找到${term.app}` : `还没有${term.app}`}</p>
              </div>
            ) : (
              <div className="flex flex-col gap-4">
                {sessionGroups.map(({ kind, label }) => {
                  const group = sessionsOfKind(visible, kind);
                  if (!group.length) return null;
                  return <section key={kind} aria-label={label} className="flex flex-col gap-2">
                    {(search || canSee) && <h2 className="text-sm font-medium text-muted-foreground">{label}</h2>}
                    <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,240px),1fr))] gap-x-5 gap-y-3">
                      {group.map((item) => <li key={item.id}>
                        {kind === "app" ? <AppCard app={item} open={() => select(item.id)} />
                          : <Button type="button" variant="outline" onClick={() => select(item.id)} className="h-auto min-h-14 w-full justify-start rounded-[12px] py-2 text-start">
                            <span className="flex min-w-0 flex-1 flex-col gap-1"><span className="truncate">{item.title}</span><Changed at={item.updatedAt} /></span>
                          </Button>}
                      </li>)}
                    </ul>
                  </section>;
                })}
              </div>
            )}
          </div>
        </PageScroll>
        {resource.preview && <FileDetail key={resource.previewKey} item={resource.preview} pin={resource.previewPin} close={resource.closePreview} desktop lead={<SplitToggle split={split} toggle={toggleSplit} />} />}
        {resource.systemFiles && <SystemFiles desktop lead={<SplitToggle split={split} toggle={toggleSplit} />} close={resource.closeSystemFiles} />}
      </main>
    </div>
  );
}

function Changed({ at }: { at: string }) {
  return <time dateTime={at} className="text-[12px] leading-4 font-normal text-[#00040996] dark:text-[#adadad]">{formatDate(at)}</time>;
}

/** An app with its page's picture, its name and, on hover, its menu; a right click opens the same menu. */
function AppCard({ app, open }: { app: Session; open: () => void }) {
  const title = app.title || `未命名${term.app}`;
  return <AppContextMenu app={app}>
    <div className="group/card relative">
      <button type="button" onClick={open} className="block w-full overflow-hidden rounded-[16px] text-start outline-none focus-visible:ring-2 focus-visible:ring-sky-700">
        <AppCardPicture appID={app.id} />
        <span className="flex min-w-0 items-center gap-2.5 py-2.5 ps-1 pe-10">
          <AppIcon appID={app.id} className="size-8" fallback={<span aria-hidden="true" className="grid size-8 shrink-0 place-items-center text-[#676c6c] dark:text-[#adadad]"><DesktopIcon name="folder" size={22} /></span>} />
          <span className="flex min-w-0 flex-1 flex-col gap-0.5"><span className="truncate text-[14px] leading-5 font-medium">{title}</span><Changed at={app.updatedAt} /></span>
        </span>
      </button>
      <AppMenuButton app={{ id: app.id, title }}>
        <button type="button" aria-label={`${title} 的${term.app}选项`} className="absolute end-0 bottom-3 grid size-8 place-items-center rounded-full opacity-0 outline-none group-hover/card:opacity-100 hover:bg-black/5 focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-sky-700 data-[state=open]:opacity-100 dark:hover:bg-white/10">
          <DesktopIcon name="ellipsis" size={20} />
        </button>
      </AppMenuButton>
    </div>
  </AppContextMenu>;
}

/** The top of the app's page over its name; a plain area of the same size while there is no picture. */
function AppCardPicture({ appID }: { appID: string }) {
  const cover = useAppCover(appID);
  return <span aria-hidden="true" className="relative block aspect-[343/228] w-full overflow-hidden rounded-[16px] bg-[#f3f4f5] dark:bg-white/[0.06]">
    {cover && <KeptPicture src={cover} className="absolute inset-0" />}
    <span className="absolute inset-0 rounded-[inherit] inset-ring inset-ring-black/8 group-hover/card:bg-black/[0.03] dark:inset-ring-white/10" />
  </span>;
}
