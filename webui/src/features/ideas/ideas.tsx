import { CircleCheck as SelectedCircle, Circle } from "lucide-react";
import { Bookmark, BookMarked, Calendar, CircleCheck, EyeOff, FileText, List, MessageCircle, RotateCw, SquareStack, Table, ThumbsDown, ThumbsUp, WandSparkles } from "@/components/ui/icons";
import { CatalogIcon } from "@/components/ui/catalog-icon";
import type { LucideIcon } from "lucide-react";
import { ContextMenu, DropdownMenu } from "radix-ui";
import { Fragment, useEffect, useRef, useState } from "react";
import { Loading, PageLoadError } from "@/components/ui/feedback";
import { APIError, api, newRequestID } from "@/client/api";
import type { CardOf, IdeaDetail, IdeaSelection, IdeaSummary } from "@/client/api";
import { errorMessage } from "@/client/format";
import { isPhone } from "@/lib/phone";
import { DetentSheet } from "@/components/ui/detent-sheet";
import { cardAction, DesktopCard } from "@/components/ui/desktop-card";
import { desktopMenuDanger, desktopMenuPanel, desktopMenuRow, desktopMenuRule } from "@/components/ui/desktop-menu";
import { Glyph } from "@/components/ui/glyph";
import { PressMenu, pressable, pressMenuDestructive, pressMenuPanel, pressMenuRow } from "@/components/ui/press-menu";
import { IdeaSkeletonRow, Shimmer } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { term } from "@/lib/skin-theme";

type Idea = { id: string; icon: string; title: string; summary: string; contents: { icon: LucideIcon; text: string }[]; prompt: string };

const gettingStarted: Idea[] = [
  {
    id: "weekend", icon: "sun", title: "安排一个轻松周末",
    summary: "一起想几个符合你兴趣和时间的周末活动。",
    contents: [{ icon: MessageCircle, text: "先聊聊你这周末的时间和偏好" }, { icon: Calendar, text: "列出几种可调整的活动安排" }],
    prompt: "帮我安排一个轻松的周末。先问我有多少时间、想出门还是待在家，再根据我的回答建议几个活动。",
  },
  {
    id: "notes", icon: "inbox_tray", title: "整理已有笔记",
    summary: "把你愿意粘贴过来的笔记，整理成便于继续使用的资料。",
    contents: [{ icon: FileText, text: "提炼你发送的笔记中的主题和要点" }, { icon: List, text: "标出待确认的事项和下一步" }],
    prompt: "我想整理一些已有笔记。先请我贴一小段愿意分享的内容，然后帮我提炼主题、待确认事项和下一步。",
  },
  {
    id: "subscriptions", icon: "credit_card", title: "盘点订阅",
    summary: "把你提供的订阅、费用和续费日期列成一张清单。",
    contents: [{ icon: Table, text: "按费用、使用频率和续费日期整理" }, { icon: CircleCheck, text: "标出值得你重新评估的订阅" }],
    prompt: "帮我盘点订阅。先让我列出几项订阅的名称、费用和使用频率，再给我一份继续使用或重新评估的清单。",
  },
  {
    id: "guide", icon: "seedling", title: "认识 Sprout",
    summary: "从一个小任务开始，了解怎么和助理一起把事情做清楚。",
    contents: [{ icon: MessageCircle, text: "用一段简短对话确定一个小目标" }, { icon: RotateCw, text: "拿到第一版结果，再根据反馈调整" }],
    prompt: "带我用一个简单的小任务认识 Sprout。先给我两个可以在聊天里完成的例子，让我选一个，再做第一版。",
  },
];

const productivity: Idea[] = [
  {
    id: "reading", icon: "books", title: "做一份阅读清单",
    summary: "围绕想学的主题，安排读什么和先读什么。",
    contents: [{ icon: BookMarked, text: "按你的主题、水平和时间安排阅读顺序" }, { icon: Bookmark, text: "给每一阶段留一个可检查的问题" }],
    prompt: "帮我做一份阅读清单。先问我想了解的主题、已有基础和每周能用的时间，再给我一个分阶段的计划。",
  },
  {
    id: "follow-up", icon: "bell", title: "跟进一件关心的事",
    summary: "确定关注哪些变化，以及什么情况下值得回来看。",
    contents: [{ icon: List, text: "整理关注项、变化信号和复查时间" }, { icon: CircleCheck, text: "拟好一份可由你确认的跟进计划" }],
    prompt: "我有一件事想跟进。先问我想关注什么、哪些变化值得回来查看，再和我拟一份跟进计划。",
  },
  {
    id: "script", icon: "studio_microphone", title: "起草一份口播稿",
    summary: "从主题、受众和时长出发，整理提纲和口播初稿。",
    contents: [{ icon: List, text: "确定开头和主要信息的顺序" }, { icon: MessageCircle, text: "写一版读起来自然的口播稿" }],
    prompt: "帮我起草一份口播稿。先问我选题、受众和时长，再给我一个提纲和一版易于朗读的初稿。",
  },
  {
    id: "task", icon: "puzzle_piece", title: "拆解一个复杂任务",
    summary: "把一个大任务拆成按优先级排列的行动。",
    contents: [{ icon: SquareStack, text: "明确目标、约束和需要确认的事项" }, { icon: CircleCheck, text: "列出下一步能动手完成的行动" }],
    prompt: "帮我拆解一个复杂任务。先问我目标、时间限制和当前进度，再给我一份按优先级排列的行动清单。",
  },
];

type ExecuteIdea = (id: string, selection: IdeaSelection, requestID: string) => Promise<void>;
const rule = "h-px bg-black/9 dark:bg-white/9";
const secondary = "text-muted-foreground";
/** One thing a desktop idea brings: a row with an inset rule under it. */
const includedRow = "relative flex items-center gap-3 py-2.5 text-start after:absolute after:inset-x-0 after:bottom-0 after:h-px after:bg-black/9 last:after:hidden dark:after:bg-white/9";

export function Ideas({ canStart, start, execute, showTitle = true, desktop = false }: { canStart: boolean; start: (text: string) => void; execute: ExecuteIdea; /** The desktop page draws its own title. */ showTitle?: boolean;
  /** The desktop rows: 44 pt symbol, 16/22 title and 14/20 summary, 68 pt apart without rules; groups 32 pt apart. */
  desktop?: boolean }) {
  const [selection, setSelection] = useState<Idea>();
  return <div className={cn("flex min-w-0 flex-col", desktop && "gap-8")}>
    <RunnableIdeas execute={execute} showTitle={showTitle} desktop={desktop}
      builtIn={[{ label: "对话灵感", items: gettingStarted }, { label: "效率提升", items: productivity }].map(({ label, items }) => ({
        label, rows: items.map((item) => <BuiltInRow key={item.id} item={item} select={setSelection} canStart={canStart} start={start} desktop={desktop} />),
      }))} />
    {selection && <IdeaSheet title={selection.title} icon={selection.icon} close={() => setSelection(undefined)}
      note={canStart ? undefined : "请先配置可用的聊天模型。"}
      start={{ title: "立即开始", enabled: canStart, action: () => { const { prompt } = selection; setSelection(undefined); start(prompt); } }}>
      <p className={cn("text-lg", desktop && "text-base", secondary)}>{selection.summary}</p>
      {!desktop && <div aria-hidden="true" className={rule} />}
      <h3 className={cn("font-semibold", desktop ? "text-base" : "text-lg")}>包含哪些内容</h3>
      <ul className={desktop ? "-mt-2.5 flex flex-col" : "flex flex-col gap-4"}>
        {selection.contents.map(({ icon: Icon, text }) => desktop
          ? <li key={text} className={cn(includedRow, "after:start-14")}>
            <span aria-hidden="true" className="grid size-11 shrink-0 place-items-center rounded-full bg-[#0264d4]/10 text-link dark:bg-[#1493ff]/15"><Icon className="size-5" strokeWidth={1.8} /></span>
            <span className="min-w-0 flex-1 text-base leading-5">{text}</span>
          </li>
          : <li key={text} className="flex items-start gap-3 text-base">
            <Icon aria-hidden="true" className="mt-0.5 size-[18px] shrink-0 text-link" strokeWidth={1.8} />{text}
          </li>)}
      </ul>
    </IdeaSheet>}
  </div>;
}

type IdeaRows = { label: string; rows: React.ReactElement[] };

/** The service's ideas by the category the assistant gave them, then the built-in groups; groups of the same name are one. */
function RunnableIdeas({ execute, builtIn, showTitle = true, desktop = false }: { execute: ExecuteIdea; builtIn: IdeaRows[]; showTitle?: boolean; desktop?: boolean }) {
  const [items, setItems] = useState<IdeaSummary[]>();
  const [selected, setSelected] = useState<IdeaSummary>();
  const [notice, setNotice] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [actionError, setActionError] = useState("");
  const [starting, setStarting] = useState(false);
  const retry = useRef<{ idea: string; id: string }>(null);

  async function start(item: IdeaSummary) {
    if (starting) return;
    if (retry.current?.idea !== item.id) retry.current = { idea: item.id, id: newRequestID() };
    setActionError("");
    setStarting(true);
    try {
      await execute(item.id, { mode: "full" }, retry.current.id);
      retry.current = null;
    } catch (failure) {
      setActionError(errorMessage(failure));
    } finally {
      setStarting(false);
    }
  }

  // iOS: 不感兴趣 takes the idea off the list at once; it comes back if the service did not record it.
  async function send(kind: Feedback, item: IdeaSummary) {
    setActionError("");
    const before = items;
    if (kind === "notInterested") {
      setSelected(undefined);
      setItems((current) => current?.filter((entry) => entry.id !== item.id));
    }
    try {
      await api.ideaFeedback(item.id, kind === "more" ? "feedback_up" : "feedback_down");
    } catch (failure) {
      setItems(before);
      setActionError(`没能记下这条反馈：${errorMessage(failure)}`);
    }
  }

  // 隐藏 and 不感兴趣 hide the card for good on the service; whatever the idea already produced stays.
  const hide = async (item: IdeaSummary, how: "dismiss" | "feedback_down") => {
    setActionError("");
    try {
      if (how === "dismiss") await api.dismissIdea(item.id);
      else await api.ideaFeedback(item.id, "feedback_down");
      setItems((current) => current?.filter((entry) => entry.id !== item.id));
    } catch (failure) {
      setActionError(`没能更新这个${term.idea}：${errorMessage(failure)}`);
    }
  };

  useEffect(() => {
    const controller = new AbortController();
    setItems(undefined);
    setNotice("");
    void api.ideas(controller.signal).then((result) => {
      if (!controller.signal.aborted) setItems(result);
    }).catch((failure: unknown) => {
      if (controller.signal.aborted) return;
      // A service without runnable ideas still shows the built-in groups (iOS treats 404 as an empty list).
      if (failure instanceof APIError && failure.status === 404) setItems([]);
      else setNotice(errorMessage(failure));
    });
    return () => controller.abort();
  }, [attempt]);

  useEffect(() => {
    const deadlines = (items ?? []).map(item => Date.parse(item.expiresAt ?? "")).filter(Number.isFinite);
    if (!deadlines.length) return;
    const wait = Math.min(...deadlines) - Date.now();
    const timer = window.setTimeout(() => {
      const now = Date.now();
      setItems(rows => rows?.filter(item => !(Date.parse(item.expiresAt ?? "") <= now)));
    }, Math.max(0, Math.min(wait, 2_147_483_647)));
    return () => window.clearTimeout(timer);
  }, [items]);

  const groups: IdeaRows[] = [];
  const add = (label: string, rows: React.ReactElement[]) => {
    const known = groups.find((group) => group.label === label);
    if (known) known.rows.push(...rows);
    else groups.push({ label, rows: [...rows] });
  };
  for (const item of items ?? []) add(item.category, [<li key={item.id} className={cn(desktop && "group/idea relative")}>
    <IdeaRow icon={item.icon} title={item.title} summary={item.summary} open={() => setSelected(item)} desktop={desktop}
      menu={ideaMenuItems(ContextMenu, { enabled: !starting, start: () => void start(item), feedback: (kind) => void send(kind, item) })} />
    {desktop && <IdeaMenu title={item.title} enabled={!starting} start={() => void start(item)} hide={() => void hide(item, "dismiss")} notInterested={() => void hide(item, "feedback_down")} />}
  </li>]);
  // Ideas without a category come first, under the page title.
  groups.sort((a, b) => Number(Boolean(a.label)) - Number(Boolean(b.label)));
  for (const { label, rows } of builtIn) add(label, rows);

  return <><section aria-labelledby="ideas-title" className="flex min-w-0 flex-col">
    <h1 id="ideas-title" className={showTitle ? "text-3xl leading-[30px] font-bold" : "sr-only"}>{term.idea}</h1>
    {notice ? <div className="py-10">
      <PageLoadError testID="ideas-error" message={`无法加载“${term.idea}”。下拉即可重试。`} retry={() => setAttempt((count) => count + 1)} />
    </div> : !items ? <Shimmer label={`正在加载${term.idea}`} testID="ideas-loading">
      <IdeaSkeletonRow /><IdeaSkeletonRow /><IdeaSkeletonRow />
    </Shimmer> : null}
    {actionError && <p role="alert" className="pt-2 text-sm text-destructive">{actionError}</p>}
    {selected && <ExecutionSheet summary={selected} close={() => setSelected(undefined)} execute={execute} feedback={(kind) => void send(kind, selected)} />}
  </section>
  {/* Groups are separated by a rule that runs edge to edge; rows inside a group use inset rules. */}
  {groups.map(({ label, rows }, index) => <Fragment key={label}>
    {!desktop && (index > 0 || Boolean(notice) || !items) && <div aria-hidden="true" className={cn("-mx-4", rule)} />}
    <IdeaGroup label={label} rows={rows} desktop={desktop} />
  </Fragment>)}</>;
}

function BuiltInRow({ item, select, canStart, start, desktop }: { item: Idea; select: (idea: Idea) => void; canStart: boolean; start: (text: string) => void; desktop: boolean }) {
  return <li className={cn(desktop && "group/idea relative")}>
    <IdeaRow icon={item.icon} title={item.title} summary={item.summary} open={() => select(item)} desktop={desktop}
      menu={ideaMenuItems(ContextMenu, { enabled: canStart, start: () => start(item.prompt) })} />
    {desktop && <IdeaMenu title={item.title} enabled={canStart} start={() => start(item.prompt)} />}
  </li>;
}

function IdeaGroup({ label, rows, desktop = false }: IdeaRows & { desktop?: boolean }) {
  return <section className="min-w-0" aria-label={label || term.idea}>
    {label && <h2 className={desktop ? "text-xl font-semibold" : "pt-5 pb-[3px] text-2xl leading-7 font-bold"}>{label}</h2>}
    <ul className={cn(desktop && "-mx-3", desktop && label && "mt-2")}>
      {rows.map((row, index) => <Fragment key={row.key}>
        {index > 0 && !desktop && <li aria-hidden="true" className={rule} />}
        {row}
      </Fragment>)}
    </ul>
  </section>;
}

/** The desktop idea options: a 24 pt … always shown 12 pt in from the top-right: 立即开始, and for the service's ideas 隐藏 and 不感兴趣 (neither deletes what the idea made). */
function IdeaMenu({ title, enabled, start, hide, notInterested }: { title: string; enabled: boolean; start: () => void; hide?: () => void; notInterested?: () => void }) {
  const icon = { "aria-hidden": true, className: "size-[18px]", strokeWidth: 1.65 } as const;
  return <DropdownMenu.Root modal={false}>
    <DropdownMenu.Trigger asChild>
      <button type="button" aria-label={`${title}：${term.idea}选项`} title="选项"
        className="absolute end-3 top-3 grid size-6 place-items-center rounded-full text-muted-foreground outline-none group-hover/idea:text-foreground hover:bg-black/[0.05] focus-visible:outline-2 focus-visible:outline-ring data-[state=open]:bg-black/[0.05] dark:hover:bg-white/10">
        <DesktopIcon name="ellipsis" size={18} />
      </button>
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4} aria-label={`${term.idea}选项`} className={desktopMenuPanel}>
        <DropdownMenu.Item disabled={!enabled} onSelect={start} className={desktopMenuRow}><WandSparkles {...icon} />立即开始</DropdownMenu.Item>
        {hide && <DropdownMenu.Item onSelect={hide} className={desktopMenuRow}><EyeOff {...icon} />隐藏</DropdownMenu.Item>}
        {notInterested && <DropdownMenu.Item onSelect={notInterested} className={desktopMenuRow}><ThumbsDown {...icon} />不感兴趣</DropdownMenu.Item>}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}

/** Phones: a tap opens the idea, a long press its menu (iOS `IdeaListItem`). */
function IdeaRow({ icon, title, summary, open, menu, desktop = false }: {
  icon: string; title: string; summary: string; open: () => void; menu: React.ReactNode; desktop?: boolean;
}) {
  if (desktop) return <button type="button" onClick={open}
    className="flex w-full min-w-0 items-start gap-3 rounded-xl p-3 pe-12 text-start outline-none hover:bg-black/[0.03] focus-visible:outline-2 focus-visible:outline-ring dark:hover:bg-white/5">
    <CatalogIcon kind="idea" name={icon} desktop={desktop} />
    <span className="flex min-w-0 flex-1 flex-col">
      <span className="text-base font-medium wrap-anywhere">{title}</span>
      <span className="text-base leading-5 text-muted-foreground wrap-anywhere">{summary}</span>
    </span>
  </button>;
  return <PressMenu label={`${title}：${term.idea}操作`} items={menu}><button type="button" onClick={open} className={cn("flex w-full min-w-0 items-start gap-[13px] py-[21px] text-start focus-visible:outline-2 focus-visible:outline-offset-2", pressable)}>
    <CatalogIcon kind="idea" name={icon} desktop={desktop} />
    <span className="flex min-w-0 flex-1 flex-col gap-1.5">
      <span className="text-lg font-semibold wrap-anywhere">{title}</span>
      <span className={cn("text-base leading-5 wrap-anywhere", secondary)}>{summary}</span>
    </span>
  </button></PressMenu>;
}

type IdeaStart = { title: string; enabled: boolean; action: () => void; feedback?: (kind: Feedback) => void };

/** iOS presents each idea as a sheet with an inline title, scrolling content and the action bar at the bottom; the desktop as a card. */
function IdeaSheet({ title, icon, close, busy = false, children, note, start }: {
  title: string; icon: string; close: () => void; busy?: boolean; children: React.ReactNode; note?: string; start?: IdeaStart;
}) {
  const [phone] = useState(isPhone);
  const heading = <><CatalogIcon kind="idea" name={icon} />{title}</>;
  if (phone) return <DetentSheet title={title} description={`${term.idea}详情`} close={close} closeLabel="关闭" rest={0.62} locked={busy}
    footer={<div className="flex shrink-0 flex-col gap-2 pb-[max(8px,env(safe-area-inset-bottom))]">
      {note && <p role="status" className={cn("px-5 text-sm", secondary)}>{note}</p>}
      {start && <IdeaActionBar {...start} />}
    </div>}>
    <div className="flex flex-col gap-4 px-5 pt-[24px] pb-[18px]">
      <p aria-hidden="true" className="flex flex-col items-center gap-2 px-10 text-center text-lg font-semibold">{heading}</p>
      {children}
    </div>
  </DetentSheet>;
  return <DesktopCard title={title} description={`${term.idea}详情`} className="max-w-[600px]" close={close} locked={busy}
    footer={start && <>
      {note && <p role="status" className={cn("mb-2 text-sm", secondary)}>{note}</p>}
      <div className="flex items-center gap-2">
        <IdeaActionsMenu {...start} desktop trigger={<button type="button" aria-label={`更多${term.idea}操作`} title={`更多${term.idea}操作`}
          className="grid size-11 shrink-0 place-items-center rounded-full bg-[#efefef] outline-none hover:bg-[#e6e6e6] focus-visible:ring-2 focus-visible:ring-ring dark:bg-white/10 dark:hover:bg-white/15"><DesktopIcon name="ellipsis" size={21} /></button>} />
        <button type="button" disabled={!start.enabled} onClick={start.action} className={cardAction}><WandSparkles aria-hidden="true" className="size-[18px]" strokeWidth={1.8} />{start.title}</button>
      </div>
    </>}>
    <div className="flex flex-col gap-4">{children}</div>
  </DesktopCard>;
}

type Feedback = "more" | "notInterested";

/** iOS `IdeaMenuItems`: 立即开始; for ideas the service keeps, 更多类似内容 and a red 不感兴趣 below a divider. */
function ideaMenuItems(menu: typeof ContextMenu | typeof DropdownMenu, { title = "立即开始", enabled, start, feedback, desktop = false }: {
  title?: string; enabled: boolean; start: () => void; feedback?: (kind: Feedback) => void; desktop?: boolean;
}) {
  const { Item, Separator } = menu;
  const row = desktop ? desktopMenuRow : pressMenuRow;
  const icon = { "aria-hidden": true, className: "size-[18px]", strokeWidth: 1.8 } as const;
  return <>
    <Item className={row} disabled={!enabled} onSelect={start}><WandSparkles {...icon} />{title}</Item>
    {feedback && <>
      <Separator className={desktop ? desktopMenuRule : "mx-2 my-1 h-px bg-secondary"} />
      <Item className={row} onSelect={() => feedback("more")}><ThumbsUp {...icon} />更多类似内容</Item>
      <Item className={cn(row, desktop ? desktopMenuDanger : pressMenuDestructive)} onSelect={() => feedback("notInterested")}><ThumbsDown {...icon} />不感兴趣</Item>
    </>}
  </>;
}

function IdeaActionsMenu({ title, enabled, action, feedback, trigger, desktop = false }: IdeaStart & { trigger: React.ReactNode; desktop?: boolean }) {
  return <DropdownMenu.Root modal={false}>
    <DropdownMenu.Trigger asChild>{trigger}</DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content side="top" align="start" sideOffset={8} collisionPadding={12} aria-label={`更多${term.idea}操作`} className={desktop ? desktopMenuPanel : cn(pressMenuPanel, "z-60")}>
        {ideaMenuItems(DropdownMenu, { title, enabled, start: action, feedback, desktop })}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}

/** Bottom of an idea sheet: the “…” menu and the blue start button (iOS `IdeaActionBar`). */
function IdeaActionBar({ title, enabled, action, feedback }: IdeaStart) {
  return <div className="flex items-center gap-2.5 px-5 py-2">
    <IdeaActionsMenu title={title} enabled={enabled} action={action} feedback={feedback} trigger={
      <button type="button" aria-label={`更多${term.idea}操作`} className="grid size-[50px] shrink-0 place-items-center rounded-full bg-[#eaeaec] text-foreground dark:bg-[#1f1f1f]">
        <Glyph name="more" size={24} />
      </button>} />
    <button type="button" disabled={!enabled} onClick={action}
      className="min-h-[50px] flex-1 rounded-full bg-primary text-lg font-semibold text-white disabled:bg-secondary disabled:text-muted-foreground">
      {title}
    </button>
  </div>;
}

/** An idea quoted in the chat. */
export function IdeaReferenceDetails({ reference, close, execute }: { reference: CardOf<"idea">; close: () => void; execute?: ExecuteIdea }) {
  return <ExecutionSheet summary={{ id: reference.id, title: reference.title, summary: reference.summary ?? "", icon: reference.iconName ?? "" }}
    chosen={reference.selectedItemIds} close={close} execute={execute} />;
}

function ExecutionSheet({ summary, chosen, close, execute, feedback }: { summary: Pick<IdeaSummary, "id" | "title" | "summary" | "icon">; chosen?: string[]; close: () => void; execute?: ExecuteIdea; feedback?: (kind: Feedback) => void }) {
  const [detail, setDetail] = useState<IdeaDetail>();
  const [checked, setChecked] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [gone, setGone] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [executing, setExecuting] = useState(false);
  const retry = useRef<{ selection: string; id: string }>(null);
  const running = useRef(false);
  const [desktop] = useState(() => !isPhone());

  useEffect(() => {
    const controller = new AbortController();
    void api.idea(summary.id, controller.signal).then((result) => {
      if (controller.signal.aborted) return;
      setDetail(result);
      const selectable = result.items.filter((item) => item.selectable).map((item) => item.id);
      const kept = selectable.filter((id) => chosen?.includes(id));
      setChecked(kept.length ? kept : selectable);
    }).catch((failure: unknown) => {
      if (controller.signal.aborted) return;
      const missing = failure instanceof APIError && failure.status === 404;
      setGone(missing);
      setError(missing ? `这个${term.idea}已不在列表里。` : errorMessage(failure));
    });
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `chosen` is fixed for one reference.
  }, [summary.id, attempt]);

  async function confirm() {
    if (running.current || !execute || !detail || !checked.length) return;
    running.current = true;
    const itemIds = detail.items.filter((item) => checked.includes(item.id)).map((item) => item.id);
    const selected: IdeaSelection = itemIds.length === detail.items.filter((item) => item.selectable).length
      ? { mode: "full" } : { mode: "selectedItems", itemIds };
    const key = JSON.stringify(selected);
    if (retry.current?.selection !== key) retry.current = { selection: key, id: newRequestID() };
    setError("");
    setExecuting(true);
    try {
      await execute(summary.id, selected, retry.current.id);
      close();
    } catch (failure) {
      setError(failure instanceof APIError && failure.status === 409 ? `这个${term.idea}刚刚在此会话开启过。请回到对话查看结果。` : errorMessage(failure));
    } finally {
      setExecuting(false);
      running.current = false;
    }
  }

  const canStart = !executing && Boolean(execute && detail) && checked.length > 0;
  return <IdeaSheet title={summary.title} icon={detail?.icon ?? summary.icon} close={close} busy={executing}
    start={gone ? undefined : { title: executing ? "正在准备" : "立即开始", enabled: canStart, action: () => void confirm(), feedback }}>
    <p className={cn(desktop ? "text-base" : "text-base leading-5", secondary)}>{summary.summary}</p>
    {!desktop && <div aria-hidden="true" className={rule} />}
    {detail ? <>
      {desktop && detail.preview.description && <p className={cn("text-base whitespace-pre-wrap", secondary)}>{detail.preview.description}</p>}
      <h3 className={cn("font-semibold", desktop ? "text-base" : "text-lg")}>包含哪些内容</h3>
      {!desktop && <p className={cn("text-base leading-5 whitespace-pre-wrap", secondary)}>{detail.preview.description}</p>}
      <ul className={cn("flex flex-col", desktop && "-mt-2.5")} aria-label="选择要加入的内容">
        {detail.items.map((item) => {
          const included = checked.includes(item.id);
          return <li key={item.id} className={cn(desktop && "border-b border-black/9 last:border-b-0 dark:border-white/9")}>
            <button type="button" role="checkbox" aria-checked={included} disabled={!item.selectable || executing}
              onClick={() => setChecked((current) => included ? current.filter((id) => id !== item.id) : [...current, item.id])}
              className={cn("w-full disabled:opacity-60", desktop ? cn(includedRow, "after:hidden outline-none focus-visible:ring-2 focus-visible:ring-ring") : "flex min-h-11 items-center gap-3 py-1 text-start")}>
              <span className="flex min-w-0 flex-1 flex-col gap-[3px]">
                <span className="text-base font-bold wrap-anywhere">{item.title}</span>
                <span className={cn("text-sm wrap-anywhere", secondary)}>{item.summary}</span>
              </span>
              <span aria-hidden="true" className="text-link">
                {desktop ? included ? <SelectedCircle className="size-5 text-success" strokeWidth={1.8} /> : <Circle className="size-5 text-black/30 dark:text-white/35" strokeWidth={1.8} />
                  : included ? <SelectedCircle className="size-[22px] fill-current text-link [&>path]:stroke-white dark:[&>path]:stroke-[#292929]" strokeWidth={2} />
                  : <Circle className="size-[22px]" strokeWidth={1.6} />}
              </span>
            </button>
          </li>;
        })}
      </ul>
    </> : !error && <Loading page label="正在加载预览" />}
    {error && <>
      <p role="alert" className={cn("text-sm", secondary)}>{error}</p>
      {!detail && !gone && <button type="button" className="self-start text-lg text-link"
        onClick={() => { setError(""); setAttempt((count) => count + 1); }}>重试</button>}
    </>}
  </IdeaSheet>;
}
