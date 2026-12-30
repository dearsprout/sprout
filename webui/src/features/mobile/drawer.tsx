import { Pin, SquareStack } from "@/components/ui/icons";
import { useLayoutEffect, useRef, useState } from "react";
import type { ComponentProps, ReactElement, ReactNode, Ref } from "react";
import { ContextMenu } from "radix-ui";
import type { Session, SessionCreation } from "@/client/api";
import { AppIcon } from "@/features/apps/app-icon";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { PressMenu, pressMenuDestructive, pressMenuRow } from "@/components/ui/press-menu";
import { Failure } from "@/components/ui/feedback";
import { sessionsOfKind, sidebarSessionGroups } from "@/features/sessions/kinds";
import { searchTerm } from "@/features/sessions/message-search";
import { MessageSearchResults } from "@/features/sessions/search-results";
import type { SidebarSearch } from "@/features/sessions/search-results";
import { cn } from "@/lib/utils";
import { SideChatMenu } from "@/features/sessions/lifecycle";
import type { SideChatManagement } from "@/features/sessions/lifecycle";
import { Glyph } from "@/components/ui/glyph";
import { GlassIcon } from "@/components/ui/glass-icon";
import { TabIcon, mobileTabs } from "./chrome";
import { useSidebarRowDrag } from "./sidebar-drag";
import { useLibraryOnlyApps } from "@/features/apps/library-only";
import { appActionGlyph, appActions, appActionTitle, useAppActions } from "@/features/apps/app-actions";
import { useAppKind } from "@/features/apps/app-menu";
import { displacedTabs, slotApp, slotTab } from "./tab-layout";
import type { BuiltInTab, TabSlot } from "./tab-layout";
import { term } from "@/lib/skin-theme";

export function MobileDrawer({ title, slots, activeSlot, selectSlot, placeSlot, restoreTab, createApp, sessions, sessionID, sessionFeedback, selectSession, create, settings, management, search, close, open, panel, className, style }: {
  /** The assistant's name, shown as the sidebar title like iOS. */
  title: string;
  /** The tab bar's five slots, listed under 导航. */
  slots: readonly TabSlot[];
  /** The slot shown now, or undefined while a page outside the bar (a sidebar app) is open. */
  activeSlot?: TabSlot;
  selectSlot: (slot: TabSlot) => void;
  placeSlot: (item: TabSlot, target: TabSlot) => void;
  /** Puts a displaced page back into the bar and opens it. */
  restoreTab: (tab: BuiltInTab) => void;
  /** Starts an app in the main chat; unavailable while the main chat cannot be used. */
  createApp?: () => void;
  search: SidebarSearch;
  /** Closes the drawer after a search hit was found. */
  close: () => void;
  open: boolean;
  panel?: Ref<HTMLElement>;
  className?: string;
  style?: React.CSSProperties;
  sessions: Session[];
  sessionID?: string;
  sessionFeedback?: ReactNode;
  selectSession: (id: string) => void;
  create: (input: SessionCreation) => void;
  settings: () => void;
  management?: SideChatManagement;
}) {
  const [searchFocused, setSearchFocused] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  const lists = useRef<HTMLDivElement>(null);
  const rowDrag = useSidebarRowDrag(lists, placeSlot, (item, target) => {
    if (!slots.includes(item) || !slots.includes(target)) return false;
    placeSlot(item, target);
    return true;
  });
  const tabRows = useRef<HTMLElement>(null);
  const rowTops = useRef(new Map<string, number>());
  // The rows a dragged tab passes slide into its old place (about 0.2 s in the design) instead of jumping.
  useLayoutEffect(() => {
    const rows = tabRows.current?.querySelectorAll<HTMLElement>("[data-slot-drop]") ?? [];
    const reduce = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    const tops = new Map<string, number>();
    rows.forEach((row) => {
      const key = row.dataset.slotDrop ?? "";
      tops.set(key, row.offsetTop);
      const before = rowTops.current.get(key);
      if (!reduce && before !== undefined && before !== row.offsetTop && row.animate) {
        row.animate([{ transform: `translateY(${before - row.offsetTop}px)` }, { transform: "none" }],
          { duration: 200, easing: "cubic-bezier(0.2, 0, 0, 1)" });
      }
    });
    rowTops.current = tops;
  }, [slots]);
  const query = search.search.query;
  // Search replaces the lists in place, like iOS: while the field is focused or holds a term.
  const searching = !sessionFeedback && (searchFocused || Boolean(searchTerm(query)));
  const visible = sessions.filter((session) => !session.archived
    && (session.kind === "app" || session.kind === "side_chat"));
  const sessionTitle = (id: string) => sessions.find((item) => item.id === id)?.title || term.app;
  // An app in the tab bar or moved into the library (移入资源) is not listed under 应用.
  const libraryOnly = useLibraryOnlyApps();
  const listed = (item: Session) => item.kind !== "app" || (!slots.includes(`app:${item.id}`) && !libraryOnly.has(item.id));
  const displaced = displacedTabs(slots);
  const draggable = !sessionFeedback;
  const rowClass = "h-11 min-w-0 justify-start gap-3.5 px-3.5 text-[17px] text-[#101010] [-webkit-touch-callout:none] select-none aria-current:bg-[#efeff1] dark:text-[#f4f4f4] dark:aria-current:bg-[#3a3a3a]";
  const dropRing = (slot: TabSlot) => rowDrag.target === slot && rowDrag.lifted !== slot
    && "outline-2 -outline-offset-2 outline-[#0264d4] dark:outline-[#1493ff]";

  function cancelSearch() {
    search.dismiss();
    search.search.cancel();
    setSearchFocused(false);
    field.current?.blur();
  }

  return (
    <aside ref={panel} data-testid="sprout-mobile-drawer" aria-label="侧边栏" aria-hidden={!open || undefined} inert={!open} tabIndex={-1} style={style}
      data-search-active={searching || undefined}
      className={cn("absolute inset-y-0 start-0 flex w-[79%] min-w-0 flex-col bg-[#f8f8f8] outline-none dark:bg-[#171717] pt-[var(--bar-inset)] pb-[max(20px,env(safe-area-inset-bottom))]", className)}>
      <h2 className="truncate px-5 pt-2.5 pb-8 text-[22px] leading-7 font-bold">{title || "Sprout"}</h2>
      <div ref={lists} className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        {searching && search.notice && <div className="px-5 pb-3"><Failure message={search.notice} /></div>}
        {searching && <MessageSearchResults mobile search={search.search} opening={search.opening} open={(hit) => search.open(hit, close)} />}
        {!searching && (
          <>
            <p className="px-5 pb-2 text-[13px] leading-[18px] font-semibold text-[#949999] dark:text-[#adadad]">导航</p>
            <nav ref={tabRows} aria-label="侧栏导航" className="flex flex-col px-2.5">
              {slots.map((slot) => {
                const tab = slotTab(slot);
                const app = slotApp(slot);
                const known = tab ? mobileTabs.find((item) => item.id === tab) : undefined;
                const label = known?.label ?? sessionTitle(app ?? "");
                const row = (
                  <Button key={slot} type="button" variant="quiet" aria-current={activeSlot === slot ? "page" : undefined}
                    data-slot-drop={slot} data-testid={tab ? `sidebar-tab-${tab}` : "sidebar-tab-app"}
                    data-lifted={rowDrag.lifted === slot || undefined}
                    className={cn(rowClass, "font-medium data-[lifted]:opacity-0", dropRing(slot))} onClick={() => selectSlot(slot)}
                    {...rowDrag.bind(slot, label, draggable, Boolean(app))}>
                    {tab ? <TabIcon tab={tab} /> : <AppIcon appID={app ?? ""} className="size-[22px]" fallback={<SquareStack aria-hidden="true" className="size-[22px]!" strokeWidth={1.7} />} />}
                    <span className="min-w-0 truncate">{label}</span>
                  </Button>
                );
                return app ? <AppRowMenu key={slot} id={app} title={label} disabled={!draggable}
                  drag={(element, event, start) => rowDrag.lift(element, event.pointerId, slot, label, start, { x: event.clientX, y: event.clientY })}>{row}</AppRowMenu> : row;
              })}
            </nav>
            <div aria-hidden="true" className="mx-5 mt-2.5 mb-4 h-px bg-[#e1e1e1] dark:bg-[#484848]" />
          </>
        )}
        {sessionFeedback && <div className="space-y-2 px-4 pb-4">{sessionFeedback}</div>}
        {!sessionFeedback && !searching && sidebarSessionGroups.map(({ kind, label, icon: Icon, empty }) => {
          const group = sessionsOfKind(visible, kind);
          return (
            <section key={kind} aria-label={label} className="mb-4">
              {kind === "side_chat" && <div aria-hidden="true" className="mx-5 mb-4 h-px bg-[#e1e1e1] dark:bg-[#484848]" />}
              <h3 className="px-5 pb-2 text-[13px] leading-[18px] font-semibold text-[#949999] dark:text-[#adadad]">{label}</h3>
              <ul className="flex min-w-0 flex-col px-2.5">
                {group.filter(listed).map((item) => {
                  const row = (
                    <Button type="button" variant="quiet" aria-current={sessionID === item.id && !activeSlot ? "true" : undefined}
                      className={cn(rowClass, "flex-1 data-[lifted]:opacity-40")}
                      data-lifted={rowDrag.lifted === `app:${item.id}` || undefined}
                      onClick={() => selectSession(item.id)} {...(kind === "app" ? rowDrag.bind(`app:${item.id}`, item.title || "未命名", draggable, true) : {})}>
                      {kind === "app" && <AppIcon appID={item.id} className="size-[22px]" fallback={<Icon aria-hidden="true" data-icon="inline-start" strokeWidth={1.65} />} />}
                      <span className="min-w-0 truncate">{item.title || "未命名"}</span>
                      {item.pinned && <><Pin aria-hidden="true" data-icon="inline-end" strokeWidth={1.65} className="ms-auto text-[#949999]" /><span className="sr-only">已置顶</span></>}
                    </Button>
                  );
                  return (
                    <li key={item.id} className="flex min-w-0 items-center">
                      {kind === "side_chat" && management ? <SideChatMenu session={item} action={management.action} pinMoves={management.pinMoves?.(item)} row={row} />
                        : kind === "app" ? <AppRowMenu id={item.id} title={item.title} disabled={!draggable}
                          drag={(element, event, start) => rowDrag.lift(element, event.pointerId, `app:${item.id}`, item.title || "未命名", start, { x: event.clientX, y: event.clientY })}>{row}</AppRowMenu> : row}
                    </li>
                  );
                })}
              </ul>
              {kind === "app" && displaced.map((tab) => {
                const { label } = mobileTabs.find((item) => item.id === tab)!;
                return <Button key={tab} type="button" variant="quiet" data-testid={`sidebar-displaced-${tab}`}
                  title="已从导航移出。点按放回导航。" data-lifted={rowDrag.lifted === `tab:${tab}` || undefined}
                  className={cn(rowClass, "mx-2.5 text-[#676c6c] dark:text-[#adadad] data-[lifted]:opacity-40")}
                  onClick={() => restoreTab(tab)} {...rowDrag.bind(`tab:${tab}`, label, draggable)}>
                  <TabIcon tab={tab} className="opacity-60" /> {label}
                </Button>;
              })}
              {kind === "app" && <Button type="button" variant="quiet" data-testid="sidebar-create-app" disabled={!createApp}
                className="mx-2.5 h-11 justify-start gap-3.5 px-3.5 text-[17px] text-[#676c6c] dark:text-[#adadad]" onClick={createApp}>
                <Glyph name="app.new" size={26} /> 创建{term.app}
              </Button>}
              {kind === "app" && displaced.length === 0 && !group.some(listed) &&
                <p className="px-5 pt-1 pb-2 text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]">说出想法，助理帮你做成{term.app}。长按可调整顺序。</p>}
              {group.length === 0 && kind === "side_chat" && <p className="px-5 text-[15px] text-[#676c6c] dark:text-[#adadad]">{empty}</p>}
            </section>
          );
        })}
      </div>
      <div className="mx-5 mt-2 flex shrink-0 items-center gap-1.5">
        <GlassIcon label="设置" glyph="gear" action={settings} />
        <Input ref={field} variant="glass" aria-label="搜索" data-testid="sidebar-search" type="search" enterKeyHint="search" placeholder="搜索" value={query}
          onChange={(event) => { search.dismiss(); search.search.setQuery(event.target.value); }}
          onFocus={() => setSearchFocused(true)} onBlur={() => setSearchFocused(false)}
          onKeyDown={(event) => {
            if (event.key === "Escape" && searching) {
              // First Escape leaves the search; the next one closes the drawer.
              event.preventDefault();
              cancelSearch();
            }
          }}
          disabled={Boolean(sessionFeedback)} className="h-11 min-w-0 flex-1 px-3.5 text-base [&::-webkit-search-cancel-button]:appearance-none" />
        {searching ? (
          <Button type="button" variant="glass" size="icon-lg" aria-label="取消搜索" data-testid="sidebar-search-cancel"
            // Keep the field focused until the click lands, so the button does not swap under the finger.
            onMouseDown={(event) => event.preventDefault()} onClick={cancelSearch} className="bg-white/60 dark:bg-[#262626]/60 p-0">
            <Glyph name="close" size={26} />
          </Button>
        ) : (
          <Button type="button" variant="glass" size="icon-lg" aria-label="发起旁聊" data-testid="sidebar-new" disabled={Boolean(sessionFeedback)} onClick={() => create({ kind: "side_chat", mode: "fresh" })} className="bg-white/60 dark:bg-[#262626]/60 p-0">
            <Glyph name="compose" size={26} />
          </Button>
        )}
      </div>
      {rowDrag.preview}
    </aside>
  );
}

/** The menu of a held app row (iOS `SidebarMenu`). Moving the finger drags the row instead. */
function AppRowMenu({ id, title, disabled, drag, children }: {
  id: string; title: string; disabled: boolean; drag: ComponentProps<typeof PressMenu>["onDrag"]; children: ReactElement;
}) {
  const kind = useAppKind(id);
  const libraryOnly = useLibraryOnlyApps().has(id);
  const run = useAppActions();
  return <PressMenu label={`${term.app}操作`} lift="capsule" disabled={disabled} onDrag={drag}
    items={appActions(kind, libraryOnly).map((action) => <ContextMenu.Item key={action}
      className={cn(pressMenuRow, action === "delete" && pressMenuDestructive)} onSelect={() => run(action, { id, title })}>
      <Glyph name={appActionGlyph[action]} size={20} />{appActionTitle[action]}
    </ContextMenu.Item>)}>{children}</PressMenu>;
}
