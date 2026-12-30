import { Archive, CircleAlert, Keyboard, PanelLeft, Plus, Search } from "@/components/ui/icons";
import { DropdownMenu, Popover } from "radix-ui";
import { forwardRef, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import type { Session, SessionCreation } from "@/client/api";
import { useLibraryOnlyApps } from "@/features/apps/library-only";
import { AppContextMenu } from "@/features/apps/app-desktop-menu";
import { AppIcon } from "@/features/apps/app-icon";
import { usePinnedApps } from "@/features/apps/app-menu";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { desktopMenuPanel, desktopMenuRow, desktopMenuRule, desktopTip } from "@/components/ui/desktop-menu";
import { RailIcon, type RailIconName } from "@/components/ui/rail-icon";
import { Input } from "@/components/ui/input";
import { sessionsOfKind } from "@/features/sessions/kinds";
import { searchTerm } from "@/features/sessions/message-search";
import { MessageSearchResults } from "@/features/sessions/search-results";
import type { SidebarSearch } from "@/features/sessions/search-results";
import { Failure } from "@/components/ui/feedback";
import { SideChatRowMenu } from "@/features/sessions/side-chat-desktop-menu";
import { dayLabel } from "@/client/format";
import { AvatarStage } from "@/features/identity/avatar-host";
import { headerCapsule, nameplateSurface } from "@/components/ui/glass";
import { avatarChrome } from "@/components/ui/toast";
import { cn } from "@/lib/utils";
import { openDownloads, openIssues } from "@/lib/repository";
import { AvatarPortrait } from "@/features/identity/portrait";
import { AssistantActivity } from "@/features/identity/assistant-activity";
import { callMotion, callMotionMs } from "@/features/voice/call-chrome";
import type { AssistantStatus, Identity } from "@/client/api";
import type { SideChatManagement } from "@/features/sessions/lifecycle";
import { term } from "@/lib/skin-theme";

export type Panel = "activity" | "approvals" | "browser" | "identity" | "mailbox" | "skills";

export type DesktopPage = "chat" | "feed" | "ideas" | "goals" | "library";

/** Every rail target is this tall. */
const railRow = 45;
/** Every rail icon shows about 22 px of ink; the four shapes of 资源 and the app pictures have more margin in their box. */
const railIcon = 26;
const railLibraryIcon = 29;

type RailItem = { id: DesktopPage | "search"; label: string; shortcut?: string; icon: RailIconName; action: () => void };

/**
 * Desktop icon rail (78 pt wide, 78×45 buttons, 36 pt round selection): 聊天 · 搜索 · 动态 · 灵感 · 目标, a rule, 资源,
 * the apps that fit the window's height with the others under 更多, 创建应用; 下载 and 设置 stay at the bottom. Hover shows a small card beside the icon at once, with the shortcut.
 * Off the chat page the top of the rail shows the assistant, which opens the status panel.
 */
export function Rail({ page, chat, search, library, feed, ideas, goals, apps, app, openApp, createApp, openSettings, openShortcuts, serviceAddress, avatar }: {
  page: DesktopPage;
  chat: () => void;
  search: () => void;
  library: () => void;
  feed: () => void;
  ideas: () => void;
  goals: () => void;
  apps: Session[];
  /** The app that is open over the page. */
  app?: string;
  openApp: (id: string) => void;
  createApp?: () => void;
  openSettings: () => void;
  openShortcuts: () => void;
  /** Shown on the 下载 card so a phone can join the same instance. */
  serviceAddress: string;
  /** Shown above the items. */
  avatar?: ReactNode;
}) {
  const [tip, setTip] = useState<{ label: string; shortcut?: string; top: number }>();
  const [menu, setMenu] = useState(false);
  // Pinned apps first, then the ones changed last; those moved into the library are only there.
  const libraryOnly = useLibraryOnlyApps();
  const pinned = usePinnedApps(apps.map(({ id }) => id));
  const listed = apps.filter(({ id }) => !libraryOnly.has(id))
    .sort((left, right) => Number(pinned.has(right.id)) - Number(pinned.has(left.id)) || Date.parse(right.updatedAt) - Date.parse(left.updatedAt));
  // What does not fit goes under 更多, which takes a place itself.
  const nav = useRef<HTMLElement>(null);
  const [room, setRoom] = useState(Infinity);
  useLayoutEffect(() => {
    const element = nav.current;
    if (!element) return;
    // Besides the apps: five pages, 资源 and 创建应用, the 16 px rule and 8 px below.
    const measure = () => { if (element.clientHeight) setRoom(Math.max(0, Math.floor((element.clientHeight - 7 * railRow - 24) / railRow))); };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  const shown = listed.length > room ? listed.slice(0, Math.max(0, room - 1)) : listed;
  const hidden = listed.slice(shown.length);
  const items: RailItem[] = [
    // Visible icon sizes: 22.5 × 19.5 bubble, 21.5 search, 21.5 feed, 15.5 × 21.5 bulb, 19.5 goals, 22 grid.
    { id: "chat", label: "聊天", shortcut: "⌘J", icon: "chat", action: chat },
    { id: "search", label: "搜索", shortcut: "⌘K", icon: "search", action: search },
    { id: "feed", label: term.feed, icon: "feed", action: feed },
    { id: "ideas", label: term.idea, icon: "ideas", action: ideas },
    { id: "goals", label: term.goal, icon: "goals", action: goals },
  ];
  function show(target: HTMLElement, label: string, shortcut?: string) {
    const rect = target.getBoundingClientRect();
    setTip({ label, shortcut, top: rect.top + rect.height / 2 });
  }
  const hoverProps = (label: string, shortcut?: string) => ({
    onMouseEnter: (event: React.MouseEvent<HTMLElement>) => show(event.currentTarget, label, shortcut),
    onMouseLeave: () => setTip(undefined),
    onFocus: (event: React.FocusEvent<HTMLElement>) => { if (event.currentTarget.matches(":focus-visible")) show(event.currentTarget, label, shortcut); },
    onBlur: () => setTip(undefined),
  });
  return (
    // Desktop: a hairline on the right; the avatar 48 pt at 40 from the top; the items 78 × 45 from 102 pt, each a
    // full-width target around a 36 pt round fill; a 16 pt rule before 资源; 下载 and 设置 end 4 pt above the bottom.
    // The items scroll when they do not fit, between the avatar and 下载.
    <aside data-testid="sprout-rail" aria-label="快捷导航" className="relative z-30 hidden h-full w-[78px] shrink-0 flex-col items-center border-e-[0.5px] border-black/10 pb-1 md:flex dark:border-white/10">
      <div className="flex h-[102px] w-full shrink-0 justify-center pt-10">{avatar}</div>
      <nav ref={nav} aria-label="页面" className="flex min-h-0 flex-1 flex-col items-center overflow-y-auto overscroll-contain pb-2 [scrollbar-width:none]"
        onScroll={() => setTip(undefined)}>
        {items.map(({ id, label, shortcut, icon, action }) => (
          <RailButton key={id} label={label} current={id === page && !app} shortcut={shortcut}
            onClick={() => { setTip(undefined); action(); }} {...hoverProps(label, shortcut)}>
            <RailIcon name={icon} />
          </RailButton>
        ))}
        <div aria-hidden="true" className="grid h-4 shrink-0 place-items-center"><div className="h-px w-7 bg-black/10 dark:bg-white/12" /></div>
        <RailButton label={term.library} current={page === "library" && !app} onClick={() => { setTip(undefined); library(); }} {...hoverProps(term.library)}>
          <RailIcon name="library" size={railLibraryIcon} />
        </RailButton>
        {shown.map((item) => <AppContextMenu key={item.id} app={item}>
          <RailButton label={item.title || `未命名${term.app}`} current={item.id === app} onClick={() => { setTip(undefined); openApp(item.id); }} {...hoverProps(item.title || `未命名${term.app}`)}>
            <RailAppIcon id={item.id} />
          </RailButton>
        </AppContextMenu>)}
        {hidden.length > 0 && <DropdownMenu.Root modal={false}>
          <DropdownMenu.Trigger asChild>
            <RailButton label={`更多${term.app}`} current={hidden.some(({ id }) => id === app)} {...hoverProps(`更多${term.app}`)}>
              <DesktopIcon name="ellipsis" size={railIcon} />
            </RailButton>
          </DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content side="right" align="end" sideOffset={-4} collisionPadding={8} aria-label={`更多${term.app}`}
              onCloseAutoFocus={() => setTip(undefined)}
              className={cn(desktopMenuPanel, "flex max-h-(--radix-dropdown-menu-content-available-height) w-[240px] flex-col")}>
              <div className="min-h-0 overflow-y-auto overscroll-contain">
                {hidden.map((item) => <DropdownMenu.Item key={item.id} className={cn(desktopMenuRow, item.id === app && "bg-black/5 dark:bg-white/10")}
                  onSelect={() => { setTip(undefined); openApp(item.id); }}>
                  <AppIcon appID={item.id} className="size-5" fallback={<DesktopIcon name="folder" size={20} />} />
                  <span className="min-w-0 flex-1 truncate">{item.title || `未命名${term.app}`}</span>
                </DropdownMenu.Item>)}
              </div>
              <DropdownMenu.Separator className={cn(desktopMenuRule, "shrink-0")} />
              <DropdownMenu.Item className={cn(desktopMenuRow, "shrink-0")} onSelect={() => { setTip(undefined); library(); }}>
                <DesktopIcon name="library" size={20} />在{term.library}中查看全部
              </DropdownMenu.Item>
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>}
        <RailButton label={`创建${term.app}`} disabled={!createApp} onClick={() => { setTip(undefined); createApp?.(); }} {...hoverProps(`创建${term.app}`)}>
          <DesktopIcon name="appNew" size={railIcon} />
        </RailButton>
      </nav>
      <DownloadCard address={serviceAddress} onHover={() => setTip(undefined)} />
      <Popover.Root open={menu} onOpenChange={setMenu}>
        <Popover.Trigger asChild>
          <RailButton label="设置" tone="secondary" {...hoverProps("设置")} onClick={() => setTip(undefined)}>
            <DesktopIcon name="menu" size={railIcon} />
          </RailButton>
        </Popover.Trigger>
        <Popover.Portal>
          <Popover.Content side="top" align="start" sideOffset={6} alignOffset={4} collisionPadding={8} aria-label="设置菜单"
            className={cn(desktopMenuPanel, "w-[220px]")}>
            {[
              { label: "键盘快捷键", shortcut: "⌘/", icon: Keyboard, action: openShortcuts },
              { label: "报告问题", icon: CircleAlert, action: openIssues },
            ].map(({ label, shortcut, icon: Icon, action }) => (
              <button key={label} type="button" onClick={() => { setMenu(false); action(); }}
                className={desktopMenuRow}>
                <Icon aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />
                <span className="flex-1">{label}</span>
                {shortcut && <kbd className="font-[inherit] text-[13px] text-[#00040996] dark:text-[#adadad]">{shortcut}</kbd>}
              </button>
            ))}
            <div aria-hidden="true" className={desktopMenuRule} />
            <button type="button" onClick={() => { setMenu(false); openSettings(); }}
              className={desktopMenuRow}>
              <Glyph name="gear" size={18} />
              <span className="flex-1">设置</span>
              <kbd className="font-[inherit] text-[13px] text-[#00040996] dark:text-[#adadad]">⌘,</kbd>
            </button>
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>
      {tip && !menu && (
        <div role="tooltip" className={cn(desktopTip, "fixed start-[70px] max-w-[260px] -translate-y-1/2")}
          style={{ top: tip.top }}>
          <span className="truncate">{tip.label}</span>{tip.shortcut && <kbd className="font-[inherit] text-[#00040996] dark:text-[#adadad]">{tip.shortcut}</kbd>}
        </div>
      )}
    </aside>
  );
}

function RailAppIcon({ id }: { id: string }) {
  return <AppIcon appID={id} className="size-7" fallback={<span className="text-[#676c6c] dark:text-[#adadad]"><DesktopIcon name="folder" size={railIcon} /></span>} />;
}

/**
 * One rail target: the whole 78 × 45 cell is clickable; the selection and hover fill is the 36 pt circle inside.
 * Desktop: the hover fill (#f3f4f5, the same as the selection) fades over 200 ms; the page icons are Lucide
 * (`RailIcon`), pure black; 下载 and 设置 are #111112.
 */
const RailButton = forwardRef<HTMLButtonElement, React.ButtonHTMLAttributes<HTMLButtonElement> & {
  label: string; current?: boolean; shortcut?: string; expanded?: boolean; tone?: "primary" | "secondary";
}>(function RailButton({ label, current, shortcut, tone = "primary", className, children, ...props }, ref) {
  return (
    <button ref={ref} type="button" aria-label={label} aria-current={current ? "page" : undefined}
      aria-keyshortcuts={shortcut?.replace("⌘", "Meta+")} {...props}
      className={cn("group grid h-[45px] w-[78px] shrink-0 place-items-center outline-none disabled:opacity-40 dark:text-[#f2f2f4]", tone === "primary" ? "text-black" : "text-[#111112]", className)}>
      <span className="grid size-9 place-items-center rounded-full transition-[background-color,opacity] duration-200 group-hover:bg-[#f3f4f5] group-focus-visible:outline-2 group-focus-visible:outline-sky-700 group-disabled:bg-transparent group-aria-[current=page]:bg-[#f3f4f5] group-aria-expanded:bg-[#f3f4f5] group-data-[state=open]:bg-[#f3f4f5] dark:group-hover:bg-[#28292b] dark:group-aria-[current=page]:bg-[#28292b] dark:group-aria-expanded:bg-[#28292b] dark:group-data-[state=open]:bg-[#28292b]">
        {children}
      </span>
    </button>
  );
});

export function ChatsButton({ toggle }: { toggle: () => void }) {
  return (
    <button type="button" aria-expanded={false} aria-label="聊天：打开聊天列表" onClick={toggle}
      className={cn(headerCapsule, "pointer-events-auto mt-3 flex h-9 shrink-0 items-center gap-1.5 self-start ps-3 pe-3.5 text-[15px] leading-5 font-medium whitespace-nowrap outline-none focus-visible:outline-2 focus-visible:outline-sky-700")}>
      <DesktopIcon name="lines" size={20} />聊天
    </button>
  );
}

const drawerIconButton = "size-9 shrink-0 rounded-full p-0";

/**
 * The chat list beside the rail (旁聊抽屉): 主聊 first, then the side chats, with 已归档的聊天 as a second
 * level in the same place. It pushes the chat aside; unless it is pinned it casts a shadow over the chat, and a click
 * there closes it.
 */
export function ChatDrawer({ sessions, mainChatID, current, sessionFeedback, onSelect, onCreate, onClose, management, search, pinned, setPinned, archive, focusSearch }: {
  sessions: Session[];
  mainChatID?: string;
  current?: string;
  sessionFeedback?: ReactNode;
  onSelect: (id: string) => void;
  onCreate: (input: SessionCreation) => void;
  onClose: () => void;
  management: SideChatManagement;
  /** Message search with the same meaning as the mobile sidebar and iOS. */
  search: SidebarSearch;
  /** 固定聊天列表: a pinned drawer ignores Escape and outside clicks. */
  pinned: boolean;
  setPinned: (pinned: boolean) => void;
  /** Draws 已归档的聊天, whose back button is given. */
  archive: (back: () => void) => ReactNode;
  /** ⇧⌘K opens the drawer with the search field focused. */
  focusSearch: boolean;
}) {
  const [searchFocused, setSearchFocused] = useState(false);
  const [archived, setArchived] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  const query = search.search.query;
  useEffect(() => { search.search.refresh(); }, [search.search.refresh]);
  useEffect(() => { if (focusSearch) field.current?.focus(); }, [focusSearch]);
  const searching = searchFocused || Boolean(searchTerm(query));
  // Apps are in the rail and the library.
  const chats = sessionsOfKind(sessions.filter((session) => !session.archived), "side_chat");

  function cancelSearch() {
    search.dismiss();
    search.search.cancel();
    setSearchFocused(false);
    field.current?.blur();
  }

  useEffect(() => {
    function dismiss(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      if (archived) setArchived(false);
      else if (pinned) return;
      else onClose();
      event.preventDefault();
    }
    document.addEventListener("keydown", dismiss);
    return () => document.removeEventListener("keydown", dismiss);
  }, [onClose, pinned, archived]);

  const row = "h-9 min-w-0 flex-1 justify-start rounded-[12px] px-2.5 py-0 text-start text-[15px] font-normal aria-current:bg-[#f3f4f5] dark:aria-current:bg-[#28292b]";
  return (
    <section id="chat-switcher" data-testid="chat-drawer" data-pinned={pinned || undefined} aria-label="聊天列表" className={cn(
      "relative z-[25] flex h-full w-[240px] shrink-0 flex-col gap-2 border-e border-black/10 bg-[#fcfcfc] p-3 motion-safe:animate-[sprout-drawer-in_200ms_cubic-bezier(.15,1,.4,1)] dark:border-white/10 dark:bg-[#171717]",
      !pinned && "shadow-[8px_0_24px_#11111214] dark:shadow-[8px_0_24px_#00000059]")}>
      {sessionFeedback ? <div className="space-y-2 p-2">{sessionFeedback}</div> : archived ? archive(() => setArchived(false)) : <>
        <div className="flex items-center gap-1.5">
          <div className="relative min-w-0 flex-1">
            <Input ref={field} variant="glass" aria-label="搜索" data-testid="sidebar-search" type="search" enterKeyHint="search" placeholder="搜索" value={query}
              onChange={(event) => { search.dismiss(); search.search.setQuery(event.target.value); }}
              onFocus={() => setSearchFocused(true)} onBlur={() => setSearchFocused(false)}
              onKeyDown={(event) => {
                if (event.key === "Escape" && searching) {
                  // First Escape leaves the search; the next one closes the list.
                  event.preventDefault();
                  cancelSearch();
                }
              }}
              className="h-9 border-[#e4e4e4] ps-[42px] [&::-webkit-search-cancel-button]:appearance-none" />
            <Search aria-hidden="true" className="pointer-events-none absolute start-4 top-1/2 size-4 -translate-y-1/2 text-[#686a6d] dark:text-[#adadad]" strokeWidth={1.65} />
          </div>
          {searching ? (
            <Button type="button" variant="quiet" className={drawerIconButton} aria-label="取消搜索" title="取消搜索" data-testid="sidebar-search-cancel"
              onMouseDown={(event) => event.preventDefault()} onClick={cancelSearch}>
              <Glyph name="close" size={22} />
            </Button>
          ) : <DropdownMenu.Root>
            <DropdownMenu.Trigger asChild>
              <Button type="button" variant="quiet" className={cn(drawerIconButton, "size-7 text-[#686a6d] hover:bg-black/5 dark:text-[#adadad] dark:hover:bg-white/10")} aria-label="聊天列表选项" title="聊天列表选项">
                <DesktopIcon name="ellipsis" size={20} />
              </Button>
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content align="end" sideOffset={6} collisionPadding={8} aria-label="聊天列表选项" className={desktopMenuPanel}>
                <DropdownMenu.CheckboxItem checked={pinned} onCheckedChange={setPinned} className={desktopMenuRow}>
                  <PanelLeft aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />
                  <span className="flex-1">固定聊天列表</span>
                  <DropdownMenu.ItemIndicator className="text-[#0264d4] dark:text-[#1493ff]">✓</DropdownMenu.ItemIndicator>
                </DropdownMenu.CheckboxItem>
                <DropdownMenu.Separator className={desktopMenuRule} />
                <DropdownMenu.Item className={desktopMenuRow} onSelect={() => setArchived(true)}>
                  <Archive aria-hidden="true" className="size-[18px]" strokeWidth={1.65} />显示已归档的聊天
                </DropdownMenu.Item>
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>}
        </div>
        {searching ? <div data-testid="sidebar-search-panel" className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
          {search.notice && <div className="px-2 pb-2"><Failure message={search.notice} /></div>}
          <MessageSearchResults search={search.search} opening={search.opening} open={(hit) => search.open(hit, onClose)} />
        </div> : <div className="flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain">
          <ul className="flex flex-col gap-0.5">
            {mainChatID && <li className="flex">
              <Button type="button" variant="quiet" className={row} aria-current={mainChatID === current ? "true" : undefined} data-testid="drawer-main-chat" onClick={() => onSelect(mainChatID)}>主聊</Button>
            </li>}
          </ul>
          <div className="mt-3 flex h-8 shrink-0 items-center justify-between ps-2.5">
            <h2 className="text-[13px] leading-[18px] font-medium text-[#686a6d] dark:text-[#adadad]">旁聊</h2>
            <Button type="button" variant="quiet" aria-label="新旁聊" title="新旁聊" onClick={() => onCreate({ kind: "side_chat", mode: "fresh" })}
              className="size-7 rounded-full p-0 text-[#686a6d] hover:bg-black/5 dark:text-[#adadad] dark:hover:bg-white/10"><Plus aria-hidden="true" className="size-[18px]!" strokeWidth={1.65} /></Button>
          </div>
          <ul className="flex flex-col gap-0.5">
            {chats.map((session) => <li key={session.id} className="group relative flex min-w-0 items-center">
              <SideChatRowMenu session={session} action={management.action} pinMoves={management.pinMoves?.(session)}>
                <Button type="button" variant="quiet" aria-current={session.id === current ? "true" : undefined} onClick={() => onSelect(session.id)}
                  className={cn(row, "gap-2 group-focus-within:bg-[#f3f4f5] group-hover:bg-[#f3f4f5] group-has-data-[state=open]:bg-[#f3f4f5] dark:group-focus-within:bg-[#28292b] dark:group-hover:bg-[#28292b] dark:group-has-data-[state=open]:bg-[#28292b]")}>
                  {session.pinned && <><Glyph name="pin" size={16} className="shrink-0 text-[#686a6d] dark:text-[#adadad]" /><span className="sr-only">已置顶</span></>}
                  <span className="min-w-0 flex-1 truncate">{session.title || "未命名"}</span>
                  <time dateTime={session.updatedAt} className="hidden shrink-0 pe-7 text-[12px] leading-4 text-[#686a6d] group-focus-within:block group-hover:block group-has-data-[state=open]:block dark:text-[#adadad]">{dayLabel(session.updatedAt)}</time>
                </Button>
              </SideChatRowMenu>
            </li>)}
          </ul>
          {!chats.length && <div data-testid="chat-drawer-empty" className="flex flex-1 flex-col items-center justify-center px-[18px] text-center">
            <Glyph name="compose" size={38} className="text-[#686a6d] dark:text-[#adadad]" />
            <h3 className="text-[15px] leading-5 font-semibold text-[#111112] dark:text-[#f4f4f4]">发起旁聊</h3>
            <p className="mt-[3px] max-w-[156px] text-[13px] leading-[17px] text-[#686a6d] dark:text-[#adadad]">想单独聊一个话题时，可以开旁聊。</p>
            <Button type="button" variant="quiet" className="mt-[15px] h-9 rounded-full bg-[#efefef] px-[15px] text-[13px] font-medium text-[#111112] hover:bg-[#e6e6e6] dark:bg-[#2a2a2c] dark:text-[#f4f4f4]" onClick={() => onCreate({ kind: "side_chat", mode: "fresh" })}>新旁聊</Button>
          </div>}
        </div>}
      </>}
    </section>
  );
}

/**
 * 下载: hovering the rail icon for about 0.7 s raises a card about using the assistant
 * anywhere. Sprout has no store listing, so the card explains how a phone joins this same instance.
 */
function DownloadCard({ address, onHover }: { address: string; onHover: () => void }) {
  const [open, setOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const timer = useRef<number>(undefined);
  function enter() {
    onHover();
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setOpen(true), 700);
  }
  function leave() {
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setOpen(false), 200);
  }
  useEffect(() => () => window.clearTimeout(timer.current), []);
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Anchor asChild>
        <RailButton label="下载 Sprout 应用" tone="secondary" aria-expanded={open}
          onMouseEnter={enter} onMouseLeave={leave} onClick={() => setOpen((value) => !value)}>
          <DesktopIcon name="download" size={railIcon} />
        </RailButton>
      </Popover.Anchor>
      <Popover.Portal>
        <Popover.Content side="right" align="end" sideOffset={10} collisionPadding={12} aria-label="随时随地使用 Sprout"
          onMouseEnter={() => window.clearTimeout(timer.current)} onMouseLeave={leave} onOpenAutoFocus={(event) => event.preventDefault()}
          className="z-60 w-[340px] rounded-[24px] border border-black/5 bg-white p-4 shadow-[0_6px_16px_#11111229,0_8px_32px_#1111121f] motion-safe:animate-[sprout-menu-in_150ms_cubic-bezier(.15,1,.4,1)] origin-bottom-left dark:border-white/10 dark:bg-[#2a2a2c]">
          <div aria-hidden="true" className="mb-4 grid h-[150px] place-items-center rounded-[16px] bg-linear-to-br from-[#dbe8ff] to-[#eef3ff] dark:from-[#1e2a44] dark:to-[#232a38]">
            <div className="flex items-end gap-3">
              <div className="h-[104px] w-[150px] rounded-[10px] bg-white/90 shadow-sm dark:bg-[#2a2a2c]" />
              <div className="h-[124px] w-[62px] rounded-[14px] border-[3px] border-white bg-white/90 shadow-sm dark:border-[#3a3a3c] dark:bg-[#2a2a2c]" />
            </div>
          </div>
          <h3 className="text-[17px] leading-6 font-semibold">随时随地使用 Sprout</h3>
          <p className="mt-1 text-[15px] leading-[22px] text-[#111112] dark:text-[#e8e8ea]">在 Mac 应用或手机浏览器中打开同一个服务地址，就能接着上次的进度继续。</p>
          <div className="mt-4 flex flex-col gap-2">
            <Button type="button" variant="secondary" className="h-11 rounded-full text-[15px]" onClick={async () => {
              try { await navigator.clipboard.writeText(address); setCopied(true); } catch { setCopied(false); }
            }}>{copied ? "已复制服务地址" : "复制服务地址"}</Button>
            <Button type="button" variant="secondary" className="h-11 rounded-full text-[15px]" onClick={openDownloads}>下载 Mac 应用</Button>
            <p className="truncate text-center text-[12px] text-[#00040996] dark:text-[#adadad]">{address}</p>
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

/** Chat page header centre: 56 pt avatar over a nameplate whose second line shows the work in progress. */
export function DesktopNameplate({ shown, identity, status, active, caption, open, expanded, call }: {
  /** False while the avatar is in the corner or hidden: only a connection problem is shown. */
  shown: boolean;
  identity: Identity;
  /** A voice call in this chat (iOS voice mode): a 170 px portrait with the plate under it, or only the plate at the top
   * while the portrait is enlarged across the pane (`heroUp` until it has shrunk back). */
  call?: { open: boolean; expanded: boolean; speaking: boolean; heroUp: boolean };
  status?: AssistantStatus;
  /** A session is selected, so a missing (expired) snapshot reads as unknown rather than idle. */
  active: boolean;
  caption?: ReactNode;
  open: () => void;
  expanded: boolean;
}) {
  const line = caption ?? (call?.open && call.speaking ? null
    : active && status?.status !== "online" ? <AssistantActivity snapshot={status} /> : null);
  if (!shown) return caption && <button type="button" onClick={open} data-testid="desktop-nameplate" {...avatarChrome}
    className={cn(nameplateSurface, "pointer-events-auto absolute inset-x-0 top-3 z-10 mx-auto flex h-9 w-fit max-w-[260px] items-center rounded-full px-3.5 text-[13px] leading-4 focus-visible:outline-2 focus-visible:outline-sky-700 [&>*]:truncate [&>p]:mt-0")}>{caption}</button>;
  if (call?.open) return <DesktopCallPlate identity={identity} line={line} call={call} />;
  return (
    <button type="button" onClick={open} aria-label={`${identity.name || "Sprout"}：助理面板`} aria-expanded={expanded} {...avatarChrome} data-testid="desktop-nameplate"
      className="pointer-events-auto absolute inset-x-0 top-3 z-10 mx-auto flex w-fit max-w-[220px] flex-col items-center rounded-[28px] outline-offset-4 focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400">
      {/* The shared avatar (`AvatarStage`) flies here from the rail or the panel. */}
      <AvatarStage id="nameplate" variant="nameplate" className="relative z-10 size-14" fallback={
        <span className="relative z-10 block size-14 overflow-hidden rounded-full bg-white shadow-[0_2px_8px_#11111214] ring-2 ring-white dark:bg-[#2a2a2c] dark:ring-[#2a2a2c]">
          <AvatarPortrait avatar={identity.avatar} status={status?.status} workKind={status?.workKind} className="size-full" />
        </span>} />
      <span className={cn(nameplateSurface, "-mt-1 flex max-w-full min-w-[50px] flex-col items-center rounded-[15px] px-[9px] py-[5px]")}>
        <span className="block max-w-full truncate text-[14px] leading-5 font-medium">{identity.name || "Sprout"}</span>
        {line && <span className="block max-w-full truncate text-[11px] leading-[14px] text-[#00040996] dark:text-[#adadad]">{line}</span>}
      </span>
    </button>
  );
}

function DesktopCallPlate({ identity, line, call }: {
  identity: Identity; line: ReactNode; call: NonNullable<Parameters<typeof DesktopNameplate>[0]["call"]>;
}) {
  const portrait = useRef<HTMLSpanElement>(null);
  const size = call.expanded ? { width: 170, height: 0 } : { width: 170, height: 170 };
  // Grows out of the 56 px nameplate portrait, as the iOS header grows its circle.
  useLayoutEffect(() => {
    portrait.current?.animate([{ width: "56px", height: "56px" }, { width: "170px", height: "170px" }],
      { duration: callMotionMs, easing: callMotion });
  }, []);
  return <div {...avatarChrome} data-testid="desktop-nameplate" className="pointer-events-none absolute inset-x-0 top-3 z-10 mx-auto flex w-fit max-w-[220px] flex-col items-center">
    <span ref={portrait} style={{ ...size, transitionTimingFunction: callMotion }}
      className={cn("relative z-10 block shrink-0 overflow-hidden rounded-full bg-white shadow-[0_2px_8px_#11111214] motion-safe:transition-[height] motion-safe:duration-[360ms] dark:bg-[#2a2a2c]",
        (call.expanded || call.heroUp) && "invisible")}>
      <AvatarPortrait avatar={identity.avatar} status={call.speaking ? "responding" : undefined} className="size-full" />
    </span>
    <span style={{ marginTop: call.expanded ? 0 : -4, transitionTimingFunction: callMotion }}
      className={cn(nameplateSurface, "flex max-w-full min-w-[50px] flex-col items-center px-[9px] py-[5px] motion-safe:transition-[margin-top] motion-safe:duration-[360ms]",
        call.expanded && !line ? "rounded-full" : "rounded-[15px]")}>
      <span className="block max-w-full truncate text-[14px] leading-5 font-medium">{identity.name || "Sprout"}</span>
      {line && <span className="block max-w-full truncate text-[11px] leading-[14px] text-[#00040996] dark:text-[#adadad]">{line}</span>}
    </span>
  </div>;
}
