import { ChevronLeft, ChevronRight, CircleCheck, Ellipsis, EllipsisVertical, MessageCircle, Pencil, RotateCw, Square, SquareCheck, SquarePlus, Trash2, WandSparkles } from "@/components/ui/icons";
import { ContextMenu, DropdownMenu } from "radix-ui";
import { Fragment, useCallback, useEffect, useEffectEvent, useId, useRef, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, api, streamGoalUpdates } from "@/client/api";
import type { Goal, GoalCategory, GoalEntry, GoalIntent, GoalReferenceTarget, OwnedGoal, OwnerGoalSnapshot } from "@/client/api";
import { PressMenu, pressable, pressMenuDestructive, pressMenuPanel, pressMenuRow } from "@/components/ui/press-menu";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { AlertCard } from "@/components/ui/alert-card";
import { BottomSheet } from "@/components/ui/bottom-sheet";
import { cardAction, cardControl, CardDialog, CardHeader, DesktopCard } from "@/components/ui/desktop-card";
import { desktopMenuDanger, desktopMenuPanel, desktopMenuRow, desktopMenuRule } from "@/components/ui/desktop-menu";
import { isPhone } from "@/lib/phone";
import { Dialog, DialogContent, DialogDescription, DialogTitle, pageContentMotion } from "@/components/ui/dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { glassPress, glassSurface } from "@/components/ui/glass";
import { Glyph } from "@/components/ui/glyph";
import type { GlyphName } from "@/components/ui/glyph";
import { Input } from "@/components/ui/input";
import { GoalSkeletonRows, Shimmer } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { completedGoalMonths, goalDate, goalKey } from "./goal-completion";
import type { GoalPlacement } from "./goal-completion";
import { useGoalView } from "./goal-options";
import type { GoalView } from "./goal-options";
import { attentionLabel, reviewTime, goalCompletionAction, goalDetailText, goalEntryText, goalHeading, goalRowSubtitle, goalStatusPresentation } from "./goal-text";
import { term } from "@/lib/skin-theme";

const goalCategories: Record<GoalCategory, string> = {
  health: "健康", relationships: "人际关系", money: "财务", career: "事业", interests: "兴趣",
  productivity: "效率提升", something_else: "其他",
};
/** The desktop names two categories differently from iOS. */
const desktopCategories: Record<GoalCategory, string> = { ...goalCategories, money: "金融", career: "职业" };

/** iOS `GoalCategory.glyph`, in iOS creation order. */
const categoryGlyphs: Record<GoalCategory, GlyphName> = {
  health: "heart", relationships: "people", money: "money", career: "career", interests: "interests",
  productivity: "productivity", something_else: "other",
};

// iOS colours: Color.secondary, .tertiary, Token.accent and Token.tracking.
const secondary = "text-[#676c6c] dark:text-[#adadad]";
const tertiary = "text-[#101010]/30 dark:text-[#f4f4f4]/30";
const accent = "text-[#0264d4] dark:text-[#1493ff]";
const trackingColor = "text-[#34a853] dark:text-[#4cc764]";

type GoalConversationAction = (goal: OwnedGoal, intent?: GoalIntent) => void;

export function Goals({ sessionID, creationSessionID, inventoryRevision, startGoal, discussGoal, canStart, view, showTitle = true }: {
  sessionID?: string;
  creationSessionID?: string;
  inventoryRevision: number;
  startGoal: (category: GoalCategory, text: string) => void;
  discussGoal?: GoalConversationAction;
  canStart: boolean;
  view: GoalView;
  /** The page title (目标 / 已完成目标). A dialog that already has its own title turns it off. */
  showTitle?: boolean;
}) {
  return <div className="flex min-w-0 flex-col">
    <GoalCollection sessionID={sessionID} creationSessionID={creationSessionID} inventoryRevision={inventoryRevision}
      startGoal={startGoal} discussGoal={discussGoal} canStart={canStart} view={view} showTitle={showTitle} />
  </div>;
}

/** A goal's page (iOS `GoalDetailScreen`): on phones a full page pushed over the list from the right, on the desktop a card. */
export function GoalReferenceDetails({ target, title, inventoryRevision, close, discussGoal }: {
  target: GoalReferenceTarget; title: string; inventoryRevision: number; close: () => void; discussGoal?: GoalConversationAction;
}) {
  const view = useGoalView();
  const [related, setRelated] = useState<OwnedGoal>();
  const [phone] = useState(isPhone);
  const shown = related ? { sessionId: related.sessionId, goalId: related.id } : target;
  const detail = <GoalCollection sessionID={shown.sessionId} historyTarget={shown} historyTitle={related ? goalHeading(related) : title}
    inventoryRevision={inventoryRevision} view={view}
    discussGoal={discussGoal} openRelated={setRelated} back={related ? () => setRelated(undefined) : phone ? close : undefined} desktop={!phone}
    closeDeletedDetail={related ? () => setRelated(undefined) : close} />;
  if (!phone) return <CardDialog close={close} className="max-w-[600px]">{detail}</CardDialog>;
  return <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
    <DialogContent showCloseButton={false} motion={false} overlayProps={{ className: "bg-transparent dark:bg-transparent" }}
      className={cn("inset-0 flex h-dvh w-full max-w-none translate-x-0 translate-y-0 flex-col gap-0 overflow-hidden rounded-none bg-[#f8f8f8] p-0 shadow-[-8px_0_24px_#0000000f] ring-0 dark:bg-[#1a1a1a]", pageContentMotion)}>
      {detail}
    </DialogContent>
  </Dialog>;
}

/** iOS `PulseDot`: a 7-point dot whose 22-point halo breathes about once a second. */
function PulseDot({ className }: { className: string }) {
  return <span aria-hidden="true" className={cn("relative grid size-[22px] shrink-0 place-items-center group-data-[desktop]/goals:size-6", className)}>
    <span className="absolute inset-0 rounded-full bg-current opacity-25 motion-safe:animate-[sprout-pulse-halo_1s_ease-in-out_infinite_alternate]" />
    <span className="size-[7px] rounded-full bg-current" />
  </span>;
}

function SectionTag({ title, tracking }: { title: string; tracking: boolean }) {
  return <h2 className={cn("flex items-center gap-[9px] text-[17px] leading-[22px] font-semibold group-data-[desktop]/goals:gap-3 group-data-[desktop]/goals:text-[18px] group-data-[desktop]/goals:leading-[26px]", tracking ? trackingColor : accent)}>
    <PulseDot className="-my-0.5" />{title}
  </h2>;
}

/** Full-width rule between goal groups (iOS `goalGroupDivider`). */
function GroupDivider() {
  // The desktop has no rule between groups, only 32 pt of app.
  return <div aria-hidden="true" className="-mx-4 mt-[19px] mb-[21px] h-px bg-black/9 group-data-[desktop]/goals:mx-0 group-data-[desktop]/goals:my-4 group-data-[desktop]/goals:bg-transparent dark:bg-white/9" />;
}

function EmptyLine({ children }: { children: ReactNode }) {
  return <p className={cn("py-3 text-[15px] leading-5", secondary)}>{children}</p>;
}

function GoalCreation({ showIntroduction, canStart, startGoal, desktop = false }: {
  showIntroduction: boolean; canStart: boolean; startGoal: (category: GoalCategory, text: string) => void; desktop?: boolean;
}) {
  const [category, setCategory] = useState<GoalCategory>();
  const names = desktop ? desktopCategories : goalCategories;
  function begin() {
    if (!category) return;
    const text = category === "interests" ? `帮我定一个个人兴趣${term.goal}` : `帮我定一个${goalCategories[category]}${term.goal}`;
    setCategory(undefined);
    startGoal(category, text);
  }
  return <>
    <section className="flex flex-col" aria-labelledby="goal-creation-title">
      <h2 id="goal-creation-title" className={desktop ? "text-[18px] leading-[26px] font-semibold" : "pb-[3px] text-[17px] font-semibold"}>创建{term.goal}</h2>
      {showIntroduction ? <p className={cn(desktop ? "pt-1 pb-2 text-[16px] leading-[22px]" : "pb-3 text-[17px] leading-[22px]", secondary)}>请选择一个类别，告诉我你想要的{term.goal}，我将为你制定一套可以动态调整的个性化方案。</p>
        : <span aria-hidden="true" className={desktop ? "h-2.5" : "h-3"} />}
      {(Object.keys(goalCategories) as GoalCategory[]).map((value) => desktop
        // Desktop: 48 pt rows 8 pt wider than the column, a grey 20 pt symbol, 16 pt name and a
        // grey chevron; the row tints on hover.
        ? <button key={value} type="button" onClick={() => setCategory(value)} aria-label={`创建${names[value]}${term.goal}`}
          className="-mx-2 flex h-12 items-center gap-3 rounded-[12px] px-2 text-start text-[16px] outline-none hover:bg-black/[0.03] focus-visible:outline-2 focus-visible:outline-sky-700 dark:hover:bg-white/5">
          <Glyph name={categoryGlyphs[value]} size={22} className="text-[#686a6d] dark:text-[#a5a5a8]" />
          <span className="flex-1">{names[value]}</span>
          <ChevronRight aria-hidden="true" className="size-4 text-[#a0a2a5] dark:text-[#6e6e72]" strokeWidth={2} />
        </button>
        : <button key={value} type="button" onClick={() => setCategory(value)}
        aria-label={`创建${goalCategories[value]}${term.goal}`}
        className="flex min-h-14 items-center gap-[6.5px] text-start text-[17px] focus-visible:outline-2 focus-visible:outline-offset-2">
        <Glyph name={categoryGlyphs[value]} size={26} className={secondary} />
        <span className="flex-1">{goalCategories[value]}</span>
        <Glyph name="plus" size={26} className={cn("-me-[4.5px]", tertiary)} />
      </button>)}
    </section>
    {category && desktop && <DesktopCard title={`创建${names[category]}${term.goal}`} description={`在聊天里完善${term.goal}`} className="max-w-[420px]" close={() => setCategory(undefined)}>
      <div className={cn("flex flex-col gap-3", secondary)}>
        <p>我们会先在聊天里一起完善你的{term.goal}。</p><p>设置好之后，你可以在这里查看进度。</p>
        {!canStart && <p role="status" className="text-[13px]">请先配置可用的聊天模型。</p>}
        <button type="button" disabled={!canStart} onClick={begin} className={cn(cardAction, "mt-3")}><WandSparkles aria-hidden="true" className="size-[18px]" strokeWidth={1.8} />立即开始</button>
      </div>
    </DesktopCard>}
    {category && !desktop && <BottomSheet title={`创建${names[category]}${term.goal}`} description={`我们会先在聊天里一起完善你的${term.goal}。设置好之后，你可以在这里查看进度。`} grabber={false} close={() => setCategory(undefined)}>
      <div className="flex flex-col gap-3.5 pb-3">
        <p aria-hidden="true" className="text-[22px] leading-7 font-semibold">创建{names[category]}{term.goal}</p>
        <div aria-hidden="true" className="flex flex-col gap-3 text-[17px] leading-[22px]">
          <p>我们会先在聊天里一起完善你的{term.goal}。</p><p>设置好之后，你可以在这里查看进度。</p>
        </div>
        {!canStart && <p role="status" className={cn("text-[13px]", secondary)}>请先配置可用的聊天模型。</p>}
        <button type="button" disabled={!canStart} onClick={begin} className="min-h-12 w-full rounded-full bg-[#0069d1] text-[17px] font-semibold text-white disabled:bg-[#e5e5e5] disabled:text-[#676c6c] dark:disabled:bg-[#3a3a3a] dark:disabled:text-[#adadad]">立即开始</button>
      </div>
    </BottomSheet>}
  </>;
}

type GoalScope = { type: "owner"; after: number };
type CollectionSnapshot = Pick<OwnerGoalSnapshot, "goals" | "tracking">;
type GoalCollectionState = { scope: GoalScope; snapshot?: CollectionSnapshot };
type GoalMutationTarget = { kind: "rename" | "delete"; goal: OwnedGoal; trigger: HTMLButtonElement | null };

function GoalCollection({ sessionID, creationSessionID, inventoryRevision, startGoal, discussGoal, canStart = false, historyTarget, historyTitle, openRelated, back, closeDeletedDetail, view, showTitle = true, desktop = false }: {
  sessionID?: string; creationSessionID?: string; inventoryRevision: number; view: GoalView;
  startGoal?: (category: GoalCategory, text: string) => void; discussGoal?: GoalConversationAction;
  canStart?: boolean; historyTarget?: GoalReferenceTarget; historyTitle?: string;
  openRelated?: (goal: OwnedGoal) => void; back?: () => void; closeDeletedDetail?: () => void; showTitle?: boolean;
  /** The detail is a desktop card. */
  desktop?: boolean;
}) {
  const [collection, setCollection] = useState<GoalCollectionState>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  const [timelineReload, setTimelineReload] = useState(0);
  const [open, setOpen] = useState("");
  const [mutation, setMutation] = useState<GoalMutationTarget>();
  const [related, setRelated] = useState<OwnedGoal>();
  const openedKey = historyTarget ? goalKey(historyTarget.sessionId, historyTarget.goalId) : open;
  const historyDetails = Boolean(historyTarget);
  const pendingRead = useRef<AbortController | null>(null);
  const lastInventoryRevision = useRef(inventoryRevision);
  const lastMutationRead = useRef(view.completion.readVersion);
  const scope = collection?.scope;
  const after = scope?.type === "owner" ? scope.after : undefined;
  const currentSnapshot = collection?.snapshot;

  const reloadSnapshot = useCallback(() => {
    pendingRead.current?.abort();
    setReload((value) => value + 1);
  }, []);

  const acceptSnapshot = useEffectEvent((snapshot: CollectionSnapshot) => {
    view.completion.acknowledge([...snapshot.goals, ...snapshot.tracking]);
  });

  useEffect(() => {
    const controller = new AbortController();
    pendingRead.current = controller;
    setLoading(true);
    const read = async () => {
      const signal = controller.signal;
      const next = await api.ownerGoalSnapshot(signal);
      if (signal.aborted) return;
      setCollection((previous) => ({ scope: previous?.scope ?? { type: "owner", after: next.revision }, snapshot: next }));
      acceptSnapshot(next);
    };
    void read().then(() => {
      if (!controller.signal.aborted) setError("");
    }).catch((failure: unknown) => {
      if (controller.signal.aborted) return;
      if (failure instanceof APIError && failure.status === 404) {
        setCollection((previous) => previous && { scope: previous.scope });
      }
      setError(historyDetails && failure instanceof APIError && failure.status === 404
        ? `原${term.goal}已不存在或不可查看。` : errorMessage(failure));
    }).finally(() => {
      if (!controller.signal.aborted) {
        pendingRead.current = null;
        setLoading(false);
      }
    });
    return () => controller.abort();
  }, [sessionID, reload, historyDetails]);

  const invalidateGoal = useEffectEvent((ownerID: string, goalID: string, change?: string) => {
    if (change === "deleted") omitGoalBranch(ownerID, goalID);
    reloadSnapshot();
    if (openedKey === goalKey(ownerID, goalID)) setTimelineReload((value) => value + 1);
  });

  const refreshVisible = useEffectEvent(() => {
    if (document.visibilityState !== "visible") return;
    reloadSnapshot();
    if (openedKey) setTimelineReload((value) => value + 1);
  });

  useEffect(() => {
    if (after === undefined || typeof EventSource === "undefined") return;
    return streamGoalUpdates(after, (update) => invalidateGoal(update.sessionId, update.goalId, update.change), () => refreshVisible());
  }, [after]);

  useEffect(() => {
    const visible = () => refreshVisible();
    document.addEventListener("visibilitychange", visible);
    window.addEventListener("online", visible);
    return () => {
      document.removeEventListener("visibilitychange", visible);
      window.removeEventListener("online", visible);
    };
  }, []);

  useEffect(() => {
    if (after === undefined || lastInventoryRevision.current === inventoryRevision) return;
    lastInventoryRevision.current = inventoryRevision;
    reloadSnapshot();
  }, [after, inventoryRevision, reloadSnapshot]);

  useEffect(() => {
    if (lastMutationRead.current === view.completion.readVersion) return;
    lastMutationRead.current = view.completion.readVersion;
    reloadSnapshot();
  }, [view.completion.readVersion, reloadSnapshot]);

  function refresh() {
    setLoading(true);
    reloadSnapshot();
    setTimelineReload((value) => value + 1);
  }

  function remember(goal: OwnedGoal) {
    const group = goal.source === "assistant_tracking" ? "tracking" : "goals";
    const key = goalKey(goal.sessionId, goal.id);
    setCollection((current) => {
      const currentSnapshot = current?.snapshot;
      const items = currentSnapshot?.[group];
      if (!current || !currentSnapshot || !items || items.some((item) => goalKey(item.sessionId, item.id) === key && item.revision > goal.revision)) return current;
      const next = [goal, ...items.filter((item) => goalKey(item.sessionId, item.id) !== key)];
      return { ...current, snapshot: { ...currentSnapshot, [group]: next } };
    });
    reloadSnapshot();
  }

  function omitGoalBranch(ownerID: string, goalID: string) {
    setCollection((current) => {
      const snapshot = current?.snapshot;
      if (!current || !snapshot) return current;
      const owned = [...snapshot.goals, ...snapshot.tracking].filter((goal) => goal.sessionId === ownerID);
      const pending = [goalID];
      const removed = new Set<string>();
      for (const id of pending) {
        if (removed.has(id)) continue;
        removed.add(id);
        for (const goal of owned) if (goal.parentGoalId === id) pending.push(goal.id);
      }
      const keep = (goal: OwnedGoal) => goal.sessionId !== ownerID || !removed.has(goal.id);
      return { ...current, snapshot: { goals: snapshot.goals.filter(keep), tracking: snapshot.tracking.filter(keep) } };
    });
  }

  const displayedGoal = (goal: OwnedGoal) => {
    const confirmed = view.completion.confirmed.get(goalKey(goal.sessionId, goal.id));
    return confirmed && confirmed.revision > goal.revision ? confirmed : goal;
  };
  const ownedGoal = (sessionId: string, goalId: string) => {
    const matches = (item: OwnedGoal) => item.id === goalId && item.sessionId === sessionId;
    const goal = currentSnapshot?.goals.find(matches) ?? currentSnapshot?.tracking.find(matches);
    return goal && displayedGoal(goal);
  };
  const childGoals = (parent: OwnedGoal) => [...(currentSnapshot?.goals ?? []), ...(currentSnapshot?.tracking ?? [])]
    .filter((goal) => goal.sessionId === parent.sessionId && goal.parentGoalId === parent.id).map(displayedGoal);
  const activeRows = (goals: OwnedGoal[]) => {
    const flow: OwnedGoal[] = [];
    const anchored: { goal: OwnedGoal; index: number }[] = [];
    for (const goal of goals.map(displayedGoal)) {
      const key = goalKey(goal.sessionId, goal.id);
      const pending = view.completion.pending.get(key)?.placement;
      const hold = view.completion.retainedActive.get(key);
      const index = pending?.type === "active" ? pending.index : hold?.index;
      if (goal.status === "archived") continue;
      if (index !== undefined) {
        anchored.push({ goal, index });
      } else if (goal.status !== "completed") {
        flow.push(goal);
      }
    }
    for (const row of anchored.sort((a, b) => a.index - b.index)) flow.splice(row.index, 0, row.goal);
    return flow;
  };
  const completedRows = () => {
    const rows = [...(currentSnapshot?.goals ?? []), ...(currentSnapshot?.tracking ?? [])].map(displayedGoal);
    return rows.flatMap((goal) => {
      const key = goalKey(goal.sessionId, goal.id);
      const pending = view.completion.pending.get(key)?.placement;
      const confirmed = view.completion.retainedCompleted.get(key);
      const hold = pending?.type === "completed" && pending.visit === view.completedVisit ? pending
        : confirmed?.visit === view.completedVisit ? confirmed : undefined;
      if (goal.status === "archived" || (!hold && goal.status !== "completed")) return [];
      return [{ goal, date: hold ? hold.date : goalDate(goal) }];
    });
  };
  const visibleGoals = activeRows(currentSnapshot?.goals ?? []);
  const visibleTracking = activeRows(currentSnapshot?.tracking ?? []);
  const card = (goal: OwnedGoal, placement: GoalPlacement, indented = false) => {
    const key = goalKey(goal.sessionId, goal.id);
    const pending = view.completion.pending.get(key);
    const failure = view.completion.errors.get(key);
    const awaitingConflictRead = failure?.competingRevision !== undefined && goal.revision <= failure.competingRevision;
    const detail = placement.type === "detail";
    const children = detail ? childGoals(goal).filter((item) => item.status !== "archived") : [];
    const commands: GoalCommands = {
      goal, updating: Boolean(pending), statusDisabled: Boolean(pending?.reversing || awaitingConflictRead),
      changeStatus: () => void view.completion.change(goal, placement),
      discuss: discussGoal && (() => discussGoal(goal)),
      addSubgoal: !goal.parentGoalId && goal.status !== "archived" && discussGoal ? () => discussGoal(goal, "add_subgoal") : undefined,
      rename: (trigger) => setMutation({ kind: "rename", goal, trigger }),
      remove: (trigger) => setMutation({ kind: "delete", goal, trigger }),
    };
    const notice = awaitingConflictRead ? `${term.goal}已更新，正在重新读取。` : failure?.text;
    if (detail) return <GoalDetail key={key} goal={goal} actions={<GoalActions inHeader desktop={desktop} {...commands} />} notice={notice} back={back} desktop={desktop}
      children={children} openChild={(child) => (openRelated ?? setRelated)(child)} timelineReload={timelineReload} />;
    return <GoalRow key={key} goal={goal} subtitles={view.subtitles} indented={indented}
      compact={placement.type === "completed"} pending={pending?.status} queued={Boolean(pending?.queued)}
      disabled={Boolean(pending?.reversing || awaitingConflictRead)} notice={notice}
      changeStatus={() => void view.completion.change(goal, placement)}
      open={() => setRelated(goal)} commands={commands} desktop={!showTitle} />;
  };
  const activeCards = (rows: OwnedGoal[]) => {
    const byKey = new Map(rows.map((goal) => [goalKey(goal.sessionId, goal.id), goal]));
    const children = new Map<string, OwnedGoal[]>();
    const roots = rows.filter((goal) => {
      const key = goal.parentGoalId && goalKey(goal.sessionId, goal.parentGoalId);
      if (!key || !byKey.has(key)) return true;
      const group = children.get(key);
      if (group) group.push(goal);
      else children.set(key, [goal]);
      return false;
    });
    const ordered = roots.flatMap((goal) => [
      { goal, indented: false },
      ...(children.get(goalKey(goal.sessionId, goal.id)) ?? []).map((goal) => ({ goal, indented: true })),
    ]);
    return ordered.map(({ goal, indented }, index) => card(goal, { type: "active", index }, indented));
  };
  const reading = loading;
  const shownError = error;
  // iOS shows placeholders only until the first snapshot; later refreshes keep the current rows in place.
  const firstRead = !currentSnapshot && reading && !shownError;
  const feedback = <>
    {shownError && <button type="button" onClick={refresh} disabled={reading} title={shownError} aria-description={shownError}
      className={cn("flex min-h-11 items-center gap-2 self-start text-[15px] disabled:opacity-50", accent)} data-testid="goals-retry">
      <RotateCw aria-hidden="true" className="size-4" strokeWidth={2} />
      {historyDetails && shownError === `原${term.goal}已不存在或不可查看。` ? `原${term.goal}已不存在或不可查看 · 重试` : `无法刷新${term.goal} · 重试`}
    </button>}
  </>;
  const mutationDialog = mutation && <GoalMutationDialog target={mutation} current={ownedGoal(mutation.goal.sessionId, mutation.goal.id)}
    hasChildren={childGoals(mutation.goal).length > 0} reading={reading} readError={Boolean(shownError)}
    refresh={refresh} close={() => setMutation(undefined)} saved={(goal) => remember({ ...goal, sessionId: mutation.goal.sessionId })}
    removed={() => {
      omitGoalBranch(mutation.goal.sessionId, mutation.goal.id);
      reloadSnapshot();
      if (historyTarget) closeDeletedDetail?.();
      else if (openedKey === goalKey(mutation.goal.sessionId, mutation.goal.id)) setOpen("");
    }} />;
  const relatedDialog = related && <GoalReferenceDetails target={{ sessionId: related.sessionId, goalId: related.id }}
    title={goalHeading(related)} inventoryRevision={inventoryRevision} close={() => setRelated(undefined)} discussGoal={discussGoal && ((goal, intent) => {
      setRelated(undefined);
      discussGoal(goal, intent);
    })} />;
  if (historyTarget) {
    const goal = ownedGoal(historyTarget.sessionId, historyTarget.goalId);
    if (goal) return <>{card(goal, { type: "detail" })}{mutationDialog}</>;
    return <>
      {desktop ? <CardHeader title={historyTitle} back={back} /> : <DetailBar back={back} />}
      <div className={cn("flex min-w-0 flex-col gap-[13px] overflow-y-auto", desktop ? "px-6 pb-6" : "px-[15px] pt-5 pb-4")}>
        <DialogDescription className="sr-only">{term.goal}详情</DialogDescription>
        {!desktop && <h2 className="text-[22px] leading-7 font-semibold wrap-anywhere">{historyTitle}</h2>}
        {firstRead ? <Loading page label={`正在加载${term.goal}`} /> : <>
          {feedback}
          {!shownError && <EmptyLine>原{term.goal}已不存在或不可查看。</EmptyLine>}
        </>}
      </div>
    </>;
  }
  const pageTitle = (text: string, spacing: string) => showTitle && <h1 className={cn("text-[25px] leading-[30px] font-bold", spacing)}>{text}</h1>;
  if (view.completed) {
    const months = completedGoalMonths(completedRows());
    return <><section aria-label={`已完成${term.goal}列表`} className="flex min-w-0 flex-col">
      {pageTitle(`已完成${term.goal}`, "pb-3")}
      {feedback}
      {firstRead ? <Loading page label={`正在加载${term.goal}`} /> : !shownError && months.length === 0 && <EmptyLine>尚无已完成的{term.goal}。</EmptyLine>}
      {months.map((month) => <section key={month.key} aria-label={month.label} className="flex min-w-0 flex-col pb-1">
        <h2 className="pb-1.5 text-[15px] font-medium">{month.label}</h2>
        {month.items.map(({ goal, date }) => card(goal, { type: "completed", visit: view.completedVisit, date }))}
      </section>)}
    </section>{mutationDialog}{relatedDialog}</>;
  }
  const order = view.priority === "tracking" ? ["tracking", "goals"] as const : ["goals", "tracking"] as const;
  if (firstRead) {
    // Real group titles with their dots, then shimmering rows (iOS `goalsSkeleton`); no page title yet.
    return <Shimmer label={`正在加载${term.goal}`} testID="goals-loading">
      {order.map((group, index) => <div key={group} className="flex flex-col gap-[9px]">
        {index > 0 && <GroupDivider />}
        <SectionTag title={group === "tracking" ? term.tracking : term.goal} tracking={group === "tracking"} />
        <GoalSkeletonRows widths={group === "tracking" ? [144, 106] : [124, 155, 107]} />
      </div>)}
    </Shimmer>;
  }
  const tracking = currentSnapshot?.tracking;
  const groups = order.filter((group) => group === "tracking" || visibleGoals.length > 0);
  const group = (name: "goals" | "tracking") => {
    const isTracking = name === "tracking";
    const rows = isTracking ? visibleTracking : visibleGoals;
    const title = isTracking ? term.tracking : term.goal;
    if (isTracking && rows.length === 0 && tracking && !shownError) {
      // The desktop shows no empty tracking group.
      if (!showTitle) return null;
      return <section key={name} aria-label={`${term.tracking}列表`} className="flex flex-col gap-1">
        <h2 className="text-[17px] font-semibold">{title}</h2>
        <p className={cn("text-[17px] leading-[22px]", secondary)}>暂无{term.tracking}</p>
      </section>;
    }
    return <section key={name} aria-label={isTracking ? `${term.tracking}列表` : `${term.goal}列表`} className="flex min-w-0 flex-col">
      <div className="pb-[9px]"><SectionTag title={title} tracking={isTracking} /></div>
      {rows.length === 0 && !shownError && <EmptyLine>{`尚无${title}`}</EmptyLine>}
      {activeCards(rows)}
    </section>;
  };
  const shownGroups = groups.filter((name) => showTitle || name !== "tracking" || visibleTracking.length > 0 || !tracking || shownError);
  return <div className="group/goals contents" data-desktop={showTitle ? undefined : ""}>
    {pageTitle(term.goal, "pb-[22px]")}
    <div className="flex min-w-0 flex-col">{feedback}</div>
    {shownGroups.map((name, index) => <div key={name} className="contents">{index > 0 && <GroupDivider />}{group(name)}</div>)}
    {creationSessionID && startGoal && <>
      {shownGroups.length > 0 && <GroupDivider />}
      <GoalCreation showIntroduction={Boolean(currentSnapshot) && !shownError && visibleGoals.length === 0}
        canStart={canStart} startGoal={startGoal} desktop={!showTitle} />
    </>}
    {mutationDialog}
    {relatedDialog}
  </div>;
}

function trimGoalTitle(title: string): string {
  return title.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "");
}

type GoalCommands = {
  goal: OwnedGoal; updating: boolean; statusDisabled: boolean; changeStatus: () => void; discuss?: () => void; addSubgoal?: () => void;
  rename: (trigger: HTMLButtonElement | null) => void; remove: (trigger: HTMLButtonElement | null) => void;
};

/**
 * iOS `GoalActionsMenu`: 讨论, complete or reopen, 添加子目标, 重命名, then 删除 after a divider. Everything
 * except 讨论 waits while the goal's status is updating. The desktop puts 重命名 and 添加子目标 before the status. The same items open from the … button and from a long press
 * on the row. SF Symbols on iOS; Lucide stands in for them.
 */
function goalMenuItems({ Item, Separator }: typeof ContextMenu | typeof DropdownMenu, { goal, updating, statusDisabled, changeStatus, discuss, addSubgoal, rename, remove }: GoalCommands, trigger?: () => HTMLButtonElement | null, desktop = false) {
  const icon = { "aria-hidden": true, className: "size-[18px]", strokeWidth: desktop ? 1.65 : 1.8 } as const;
  if (desktop) return <>
    {discuss && <><Item className={desktopMenuRow} onSelect={discuss}><MessageCircle {...icon} />讨论</Item><Separator className={desktopMenuRule} /></>}
    <Item className={desktopMenuRow} disabled={updating} onSelect={() => rename(trigger?.() ?? null)}><Pencil {...icon} />重命名</Item>
    {addSubgoal && <Item className={desktopMenuRow} disabled={updating} onSelect={addSubgoal}><SquarePlus {...icon} />添加子{term.goal}</Item>}
    <Item className={desktopMenuRow} disabled={updating || statusDisabled} onSelect={changeStatus}><SquareCheck {...icon} />{goalCompletionAction(goal.status)}</Item>
    <Separator className={desktopMenuRule} />
    <Item className={cn(desktopMenuRow, desktopMenuDanger)} disabled={updating} onSelect={() => remove(trigger?.() ?? null)}><Trash2 {...icon} />删除</Item>
  </>;
  return <>
    {discuss && <Item className={pressMenuRow} onSelect={discuss}><MessageCircle {...icon} />讨论</Item>}
    <Item className={pressMenuRow} disabled={updating || statusDisabled} onSelect={changeStatus}><SquareCheck {...icon} />{goalCompletionAction(goal.status)}</Item>
    {addSubgoal && <Item className={pressMenuRow} disabled={updating} onSelect={addSubgoal}><SquarePlus {...icon} />添加子{term.goal}</Item>}
    <Item className={pressMenuRow} disabled={updating} onSelect={() => rename(trigger?.() ?? null)}><Pencil {...icon} />重命名</Item>
    <Separator className="mx-2 my-1 h-px bg-stone-200 dark:bg-[#3a3a3a]" />
    <Item className={cn(pressMenuRow, pressMenuDestructive)} disabled={updating} onSelect={() => remove(trigger?.() ?? null)}><Trash2 {...icon} />删除</Item>
  </>;
}

/** In a row the button is the vertical ellipsis; on the detail page it is the horizontal one in the top bar. */
function GoalActions({ inHeader = false, desktop = false, ...commands }: GoalCommands & { inHeader?: boolean; desktop?: boolean }) {
  const trigger = useRef<HTMLButtonElement>(null);
  const openingDialog = useRef(false);
  const items = goalMenuItems(DropdownMenu, commands, () => {
    openingDialog.current = true;
    return trigger.current;
  }, desktop);
  return <DropdownMenu.Root modal={false}>
    <DropdownMenu.Trigger asChild>
      <button ref={trigger} type="button" aria-label={`${term.goal}操作`} title={`${term.goal}操作`}
        className={desktop && inHeader ? cardControl : inHeader ? cn("grid shrink-0 place-items-center text-[#101010] dark:text-[#f4f4f4]", detailControl)
          // The desktop's rows show it, turned level, while the pointer is on them.
          : cn("-me-2 grid h-11 w-[35px] shrink-0 place-items-center", tertiary, "group-data-[desktop]/goals:size-8 group-data-[desktop]/goals:rotate-90 group-data-[desktop]/goals:rounded-full group-data-[desktop]/goals:text-[#111112] group-data-[desktop]/goals:opacity-0 group-hover/goal:opacity-100 hover:group-data-[desktop]/goals:bg-black/5 focus-visible:opacity-100 data-[state=open]:opacity-100 dark:group-data-[desktop]/goals:text-[#f2f2f4]")}>
        {inHeader ? <Ellipsis aria-hidden="true" className={desktop ? "size-[21px]" : "size-[26px]"} /> : <EllipsisVertical aria-hidden="true" className="size-4" strokeWidth={2.4} />}
      </button>
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={6} aria-label={`${term.goal}操作`} className={desktop ? desktopMenuPanel : cn(pressMenuPanel, "z-60 min-w-44")}
        onCloseAutoFocus={(event) => {
          if (!openingDialog.current) return;
          openingDialog.current = false;
          event.preventDefault();
        }}>
        {items}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}

/**
 * A goal row (iOS `sessionGoalRow`): the checkbox glyph, the heading (two lines, one when compact) and the
 * subtitle — the summary or body when subtitles are on, otherwise the status of an unfinished goal — then
 * the actions menu. Pressing the text opens the goal's page, a long press on the row its menu.
 */
function GoalRow({ goal, subtitles, indented, compact, pending, queued, disabled, notice, changeStatus, open, commands, desktop }: {
  goal: OwnedGoal; subtitles: boolean; indented: boolean; compact: boolean; pending?: "active" | "completed"; queued: boolean;
  disabled: boolean; notice?: string; changeStatus: () => void; open: () => void; commands: GoalCommands; desktop: boolean;
}) {
  const finished = goal.status === "completed";
  const kind = goal.source === "assistant_tracking" ? term.tracking : term.goal;
  const label = pending ? (pending === "completed" ? "正在完成" : "正在恢复") + kind : goalCompletionAction(goal.status);
  const heading = goalHeading(goal);
  const subtitle = compact ? undefined : goalRowSubtitle(goal, subtitles);
  const size = compact ? 18 : 20;
  const row = <article data-goal={goal.id} className={cn("group/goal relative isolate flex min-w-0 flex-col", pressable, "group-data-[desktop]/goals:before:absolute group-data-[desktop]/goals:before:-inset-x-3 group-data-[desktop]/goals:before:inset-y-0 group-data-[desktop]/goals:before:-z-10 group-data-[desktop]/goals:before:rounded-[14px] group-data-[desktop]/goals:hover:before:bg-black/[0.03] dark:group-data-[desktop]/goals:hover:before:bg-white/5", compact ? "" : "py-[9px]", indented && "ms-[29px]")}>
    <div className={cn("flex min-w-0 gap-[9px]", compact ? "items-center" : "items-start")}>
      <button type="button" role="checkbox" aria-checked={finished} aria-busy={Boolean(pending)} aria-label={label} title={label}
        data-slot="goal-status" disabled={disabled} data-queued={queued || undefined}
        aria-description={pending && !disabled ? (queued ? "再次按下可取消排队操作" : "再次按下可在本次确认后逆转操作") : undefined}
        onClick={changeStatus} style={{ width: size }}
        className={cn("flex min-h-11 shrink-0 justify-center disabled:cursor-default", compact ? "items-center" : "items-start pt-0.5", secondary,
          finished ? "opacity-55" : "opacity-80")}>
        {pending ? <span aria-hidden="true" className="mt-1 size-4 rounded-full border-2 border-current/25 border-t-current motion-safe:animate-spin" />
          : <Glyph name={finished ? "checkbox.checked" : "checkbox"} size={size + 6} className="-mx-[3px]" />}
      </button>
      <button type="button" onClick={open} className={cn("flex min-h-11 min-w-0 flex-1 flex-col gap-1 text-start focus-visible:outline-2 focus-visible:outline-offset-2",
        compact ? "justify-center" : "justify-start")}>
        <span className={cn("wrap-anywhere", compact ? "line-clamp-1 text-[15px]" : "line-clamp-2 text-[17px] leading-[22px] font-medium group-data-[desktop]/goals:text-[16px]",
          finished || pending ? secondary : undefined)}>{heading}</span>
        {subtitle && <span className={cn("line-clamp-2 text-[15px] leading-5 wrap-anywhere group-data-[desktop]/goals:text-[14px]", secondary)}>{subtitle}</span>}
        {!compact && <TrackingStatus goal={goal} />}
      </button>
      <GoalActions desktop={desktop} {...commands} />
    </div>
    {notice && <p role="status" className={cn("ps-[29px] text-[15px]", secondary)}>{notice}</p>}
  </article>;
  const menuLabel = `${heading}：${term.goal}操作`;
  if (!desktop) return <PressMenu label={menuLabel} items={goalMenuItems(ContextMenu, commands)}>{row}</PressMenu>;
  return <ContextMenu.Root>
    <ContextMenu.Trigger asChild>{row}</ContextMenu.Trigger>
    <ContextMenu.Portal><ContextMenu.Content aria-label={menuLabel} collisionPadding={8} className={desktopMenuPanel}>{goalMenuItems(ContextMenu, commands, undefined, true)}</ContextMenu.Content></ContextMenu.Portal>
  </ContextMenu.Root>;
}

function TrackingStatus({ goal }: { goal: OwnedGoal }) {
  if (goal.source !== "assistant_tracking" || goal.status === "completed" || goal.status === "archived") return null;
  const followUp = reviewTime(goal.followUpAt);
  const due = reviewTime(goal.nextDueAt);
  return <span className={cn("flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[13px] leading-5", secondary)}>
    <span className={cn("inline-flex items-center gap-1.5 font-medium",
      goal.attentionKind === "user_action_required" && "text-[#a04d05] dark:text-[#ffbe76]",
      goal.attentionKind === "new_information" && accent)}>
      <span aria-hidden="true" className="size-1.5 rounded-full bg-current" />{attentionLabel(goal.attentionKind)}
    </span>
    {due && <time dateTime={goal.nextDueAt ?? undefined}>截止 {due}</time>}
    {followUp && <time dateTime={goal.followUpAt ?? undefined}>下次复查 {followUp}</time>}
  </span>;
}

/** A round glass button, as in the other pages' top bars. */
const detailControl = cn(glassSurface, glassPress, "size-11");

/** The detail page's top bar: back, the inline “目标详情” title and the goal's actions. */
function DetailBar({ back, actions }: { back?: () => void; actions?: ReactNode }) {
  return <div className="grid shrink-0 grid-cols-[44px_minmax(0,1fr)_44px] items-center px-4 pt-[max(8px,env(safe-area-inset-top))] pb-1">
    {back ? <button type="button" aria-label="返回" title="返回" onClick={back} className={cn("grid place-items-center", detailControl)}>
      <ChevronLeft aria-hidden="true" className="size-6" strokeWidth={2.2} />
    </button> : <span />}
    <DialogTitle className="m-0 truncate text-center text-[17px] leading-[22px] font-semibold">{term.goal}详情</DialogTitle>
    {actions ?? <span />}
  </div>;
}

/**
 * A goal's page (iOS `GoalDetailScreen`): heading, the body without the heading, a non-active status,
 * notices, 子目标, then 动态 (the goal's timeline). Progress and content are changed through the chat, as on iOS.
 */
function GoalDetail({ goal, actions, notice, back, desktop, children, openChild, timelineReload }: {
  goal: OwnedGoal; actions: ReactNode; notice?: string; back?: () => void; desktop: boolean; children: OwnedGoal[];
  openChild: (goal: OwnedGoal) => void; timelineReload: number;
}) {
  const detail = goalDetailText(goal);
  const status = goalStatusPresentation(goal.status);
  const heading = goalHeading(goal);
  return <>
    {desktop ? <CardHeader title={heading} back={back} actions={actions} className="pb-1.5" /> : <DetailBar back={back} actions={actions} />}
    <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
      <div className={cn("mx-auto flex w-full min-w-0 flex-col gap-[13px]", desktop ? "px-6 pb-7" : "max-w-[660px] px-[15px] pt-5 pb-[max(16px,env(safe-area-inset-bottom))]")}>
        <DialogDescription className="sr-only">{term.goal}详情</DialogDescription>
        {!desktop && <h2 className="text-[22px] leading-7 font-semibold wrap-anywhere">{heading}</h2>}
        {goal.source === "assistant_tracking" && <>
          {goal.summary && goal.summary !== detail && goal.summary !== heading && <p className={cn("leading-[22px] wrap-anywhere", desktop ? "text-[15px]" : "text-[17px]")}>{goal.summary}</p>}
          <TrackingStatus goal={goal} />
        </>}
        {detail && <p className={cn("leading-[22px]", desktop ? "text-[15px]" : "text-[17px]", "whitespace-pre-wrap wrap-anywhere", secondary)}>{detail}</p>}
        {status && <p className={cn("text-[15px]", secondary)}>{status}</p>}
        {notice && <p role="status" className={cn("text-[15px]", secondary)}>{notice}</p>}
        {children.length > 0 && <section aria-labelledby={`goal-children-${goal.id}`} className="flex flex-col">
          <h3 id={`goal-children-${goal.id}`} className={cn("pb-1 font-semibold", desktop ? "mt-2.5 text-[18px] leading-[26px]" : "text-[17px]")}>子{term.goal}</h3>
          {children.map((child) => <button key={goalKey(child.sessionId, child.id)} type="button" onClick={() => openChild(child)}
            className={cn("flex min-h-10 items-center gap-[9px] text-start", desktop ? "-mx-2 rounded-[10px] px-2 text-[15px] hover:bg-black/[0.03] dark:hover:bg-white/5" : "text-[17px]")}>
            {child.status === "completed" ? <SquareCheck aria-hidden="true" className={cn("size-5 shrink-0", secondary)} strokeWidth={1.8} />
              : <Square aria-hidden="true" className={cn("size-5 shrink-0", secondary)} strokeWidth={1.8} />}
            <span className="min-w-0 flex-1 wrap-anywhere">{goalHeading(child)}</span>
            <ChevronRight aria-hidden="true" className={cn("size-4 shrink-0", tertiary)} strokeWidth={2.2} />
          </button>)}
        </section>}
        {!desktop && <div aria-hidden="true" className="my-[5px] h-px bg-black/9 dark:bg-white/9" />}
        <GoalTimeline desktop={desktop} sessionID={goal.sessionId} id={goal.id} tracking={goal.source === "assistant_tracking"} refreshVersion={timelineReload} />
      </div>
    </div>
  </>;
}

function GoalMutationDialog({ target, current, hasChildren, reading, readError, refresh, close, saved, removed }: {
  target: GoalMutationTarget; current?: OwnedGoal; hasChildren: boolean; reading: boolean; readError: boolean;
  refresh: () => void; close: () => void; saved: (goal: Goal) => void; removed: () => void;
}) {
  const [base, setBase] = useState(target.goal);
  const [title, setTitle] = useState(target.goal.title || target.goal.body);
  const [pending, setPending] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [missing, setMissing] = useState(false);
  const [error, setError] = useState("");
  const saving = useRef(false);
  const composing = useRef(false);
  const input = useRef<HTMLInputElement>(null);
  const id = useId();
  const deleting = target.kind === "delete";
  const nextTitle = trimGoalTitle(title);
  const tooLong = new TextEncoder().encode(nextTitle).length > 240;
  const invalidTitle = tooLong || nextTitle.includes("\0");
  const validationError = tooLong ? `${term.goal}名称最多 240 个 UTF-8 字节。` : invalidTitle ? `${term.goal}名称含有无效字符。` : "";
  const newer = current && current.revision > base.revision ? current : undefined;
  const needsReview = conflict || Boolean(newer);
  const unavailable = missing || (!reading && !readError && !current);
  const canSave = !pending && !needsReview && current?.revision === base.revision
    && (deleting || (!invalidTitle && Boolean(nextTitle) && nextTitle !== trimGoalTitle(base.title || base.body)));

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!canSave || saving.current || composing.current) return;
    saving.current = true;
    setPending(true);
    setError("");
    try {
      if (deleting) {
        await api.deleteGoal(base.sessionId, base.id, base.revision);
        removed();
      } else {
        saved(await api.updateGoal(base.sessionId, base.id, { revision: base.revision, title: nextTitle }));
      }
      close();
    } catch (failure) {
      if (failure instanceof APIError && failure.status === 409) {
        setConflict(true);
        refresh();
      } else if (failure instanceof APIError && failure.status === 404) {
        setMissing(true);
        refresh();
      } else {
        setError(errorMessage(failure));
      }
    } finally {
      saving.current = false;
      setPending(false);
    }
  }

  return <AlertCard title={deleting ? `删除${term.goal}？` : `重命名${term.goal}`} close={close} locked={pending} submit={(event) => void submit(event)}
    message={deleting ? hasChildren ? `这个${term.goal}及其子${term.goal}将被永久移除。` : `这个${term.goal}将被永久移除。` : undefined}
    action={{ label: deleting ? pending ? "正在删除…" : "删除" : pending ? "正在保存…" : "保存", danger: deleting, disabled: !canSave }}
    onOpenAutoFocus={(event) => {
      event.preventDefault();
      if (deleting) (event.currentTarget as HTMLElement).querySelector<HTMLElement>("[data-alert-cancel]")?.focus();
      else {
        input.current?.focus();
        input.current?.select();
      }
    }}
    onCloseAutoFocus={(event) => {
      if (!target.trigger?.isConnected) return;
      event.preventDefault();
      target.trigger.focus({ preventScroll: true });
    }}>
    {!deleting && <Field>
      <FieldLabel htmlFor={id} className="sr-only">{term.goal}名称</FieldLabel>
      <Input id={id} ref={input} value={title} readOnly={pending}
        aria-invalid={invalidTitle || undefined} aria-describedby={validationError ? `${id}-error` : undefined}
        onChange={(event) => setTitle(event.target.value)}
        onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}
        onKeyDown={(event) => {
          if (event.key === "Enter" && (composing.current || event.nativeEvent.isComposing || event.keyCode === 229)) event.preventDefault();
        }} />
      {validationError && <p id={`${id}-error`} role="alert" className="text-sm text-rose-700 dark:text-rose-300">{validationError}</p>}
    </Field>}
    {error && <Failure message={error} />}
    {unavailable ? <Failure message={`原${term.goal}已不存在或不可查看。`} /> : needsReview && <div className="flex flex-col items-start gap-2 text-sm">
      <p role="status">{newer ? deleting ? `${term.goal}已更新，请确认删除「${newer.title || newer.body}」。`
        : `${term.goal}已更新，当前名称为「${newer.title || newer.body}」。你的输入仍保留。`
        : reading ? `${term.goal}已更新，正在重新读取。` : `${term.goal}已更新，请重新读取。`}</p>
      {newer ? <Button type="button" variant="outline" disabled={pending} onClick={() => {
        setBase(newer);
        setConflict(false);
        setError("");
      }}>{deleting ? "载入新版" : "载入新版并保留输入"}</Button> : !reading &&
        <Button type="button" variant="outline" onClick={refresh}>重新读取</Button>}
    </div>}
  </AlertCard>;
}

/**
 * iOS `GoalTimelineMark`: two nested 15 px circles beside the title's first line, and a light line down to the next
 * step that stops 4 px short of both. The rows are 13 px apart.
 */
function TimelineMark({ connects }: { connects: boolean }) {
  return <span aria-hidden="true" className="flex w-5 shrink-0 justify-center pt-[3.75px]">
    <svg viewBox="0 0 15 15" fill="none" stroke="currentColor" strokeWidth="1.5" className={cn("size-[15px]", secondary)}>
      <circle cx="7.5" cy="7.5" r="6.75" /><circle cx="7.5" cy="7.5" r="2.5" />
    </svg>
    {connects && <span className="absolute start-[9.25px] top-[22.75px] h-[calc(100%-10px)] w-[1.5px] rounded-full bg-black/16 dark:bg-white/16" />}
  </span>;
}

function GoalTimeline({ desktop, sessionID, id, tracking, refreshVersion }: { desktop: boolean; sessionID: string; id: string; tracking: boolean; refreshVersion: number }) {
  const [retryCursor, setRetryCursor] = useState<string>();
  const [entries, setEntries] = useState<GoalEntry[]>([]);
  const [next, setNext] = useState<string>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const pendingRead = useRef<AbortController | null>(null);

  const load = useCallback(async (before?: string) => {
    pendingRead.current?.abort();
    const controller = new AbortController();
    pendingRead.current = controller;
    setLoading(true);
    setError("");
    try {
      const page = await api.goalEntries(sessionID, id, before, controller.signal);
      if (controller.signal.aborted) return;
      setEntries((previous) => {
        if (!before) return page.entries;
        const known = new Set(previous.map((entry) => entry.id));
        return [...previous, ...page.entries.filter((entry) => !known.has(entry.id))];
      });
      setNext(page.nextCursor);
    } catch (failure) {
      if (!controller.signal.aborted) {
        setError(errorMessage(failure));
        setRetryCursor(before);
      }
    } finally {
      if (!controller.signal.aborted) {
        pendingRead.current = null;
        setLoading(false);
      }
    }
  }, [sessionID, id]);

  useEffect(() => {
    void load();
    return () => {
      pendingRead.current?.abort();
      pendingRead.current = null;
    };
  }, [load, refreshVersion]);

  // iOS `GoalDetailScreen`: the goal's “动态” — a timeline of entries with a mark, title, two-line detail and date.
  return <section className="flex min-w-0 flex-col gap-[13px]" aria-labelledby={`goal-timeline-${id}`}>
    <h3 id={`goal-timeline-${id}`} className={cn("font-semibold", desktop ? "mt-2.5 text-[18px] leading-[26px]" : "text-[17px]")}>动态</h3>
    {entries.map((entry, index) => {
      const text = goalEntryText(entry, tracking);
      const day = entryDay(entry);
      const known = day !== undefined;
      // The desktop card groups the entries by day; an entry is a check, its title and what it says.
      if (desktop) return <Fragment key={entry.id}>
        {(index === 0 || day !== entryDay(entries[index - 1])) && <p className={cn("text-[13px] leading-[18px] font-medium", index > 0 && "mt-2", secondary)}>
          {!known ? "时间未知" : day === entryDate.format(Date.now()) ? "今天" : day}</p>}
        <article className="relative flex min-w-0 items-start gap-3">
          {/* A dotted line leads to the next entry of the same day. */}
          {index < entries.length - 1 && day === entryDay(entries[index + 1]) && <span aria-hidden="true" className="absolute start-[8.5px] top-[23px] -bottom-[11px] border-s border-dotted border-black/30 dark:border-white/30" />}
          <CircleCheck aria-hidden="true" className="mt-px size-[18px] shrink-0 text-[#2e9444] dark:text-[#4cc764]" strokeWidth={1.7} />
          <div className="flex min-w-0 flex-col gap-0.5 text-[14px] leading-5">
            <p className={cn("font-medium wrap-anywhere", secondary)}>{text.title}</p>
            {text.detail && <p className={cn("whitespace-pre-wrap wrap-anywhere", secondary)}>{text.detail}</p>}
          </div>
        </article>
      </Fragment>;
      return <article key={entry.id} className="relative flex min-w-0 items-start gap-[9px]">
        <TimelineMark connects={index < entries.length - 1} />
        <div className="flex min-w-0 flex-col gap-1">
          <p className="text-[15px] font-semibold wrap-anywhere">{text.title}</p>
          {text.detail && <p className={cn("line-clamp-2 text-[15px] whitespace-pre-wrap wrap-anywhere", secondary)}>{text.detail}</p>}
          {known ? <time dateTime={entry.createdAt} className={cn("text-[13px]", tertiary)}>{day}</time>
            : <span className={cn("text-[13px]", tertiary)}>时间未知</span>}
        </div>
      </article>;
    })}
    {loading ? <p role="status" aria-label="正在加载动态" className="grid place-items-center py-[11px]">
      <span aria-hidden="true" className={cn("size-5 rounded-full border-2 border-current/25 border-t-current motion-safe:animate-spin", secondary)} />
    </p> : error ? <button type="button" title={error} aria-description={error} onClick={() => void load(retryCursor)}
      className={cn("flex min-h-11 items-center gap-2 self-start text-[17px]", accent)}>
      <RotateCw aria-hidden="true" className="size-4" strokeWidth={2} />无法加载动态 · 重试
    </button> : next ? <button type="button" onClick={() => void load(next)} className={cn("min-h-11 self-start text-[17px]", accent)}>加载更多动态</button>
      : entries.length === 0 && <p className={cn("text-[15px]", secondary)}>还没有动态。</p>}
  </section>;
}

function entryDay({ createdAt }: GoalEntry) {
  const time = Date.parse(createdAt);
  return Number.isFinite(time) && time !== 0 ? entryDate.format(time) : undefined;
}

const entryDate = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long", day: "numeric" });
