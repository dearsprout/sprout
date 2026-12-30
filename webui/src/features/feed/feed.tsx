import { Check, HeartOff } from "@/components/ui/icons";
import { CatalogIcon } from "@/components/ui/catalog-icon";
import { ContextMenu, DropdownMenu } from "radix-ui";
import { Fragment, useEffect, useRef, useState } from "react";
import type { FormEvent, MutableRefObject, ReactNode, RefObject } from "react";
import { Failure, PageLoadError } from "@/components/ui/feedback";
import { APIError, api, newRequestID } from "@/client/api";
import type { FeedPost, FeedReaction } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Glyph } from "@/components/ui/glyph";
import { ImageHero } from "@/components/ui/image-hero";
import { PressMenu, pressable, pressMenuRow } from "@/components/ui/press-menu";
import { feedImageSource } from "./feed-image";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { InlineMarkdown } from "@/components/ui/inline-markdown";
import { MessageMarkdown } from "@/features/chat/message-markdown";
import { FeedSkeleton } from "@/components/ui/skeleton";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { FormSheet } from "@/components/ui/form-sheet";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { tapHaptic } from "@/lib/haptics";
import { cn } from "@/lib/utils";
import { pickReaction, positiveReaction, reactionChoices, reactionLabel, tapReaction } from "./feed-reaction";
import { ScheduleEditor } from "./feed-schedule";
import { FeedSearchDialog } from "./feed-search";
import { FeedPromptDialog } from "./feed-prompt-dialog";
import { useFeed } from "./use-feed";
import { useFeedScroll } from "./use-feed-scroll";
import { term } from "@/lib/skin-theme";

/** Feed actions kept outside the list, for the mobile prompt panel's menu. */
export type FeedTools = { run?: () => void; schedule?: () => void; search?: () => void; regenerate?: () => void; editPrompt?: () => void };

export function Feed({ sessionID, modelOverride, hasTextModel, discuss, editPrompt, tools, promptRevision = 0, promptInHeader = false, desktop = false }: {
  sessionID?: string;
  modelOverride?: string;
  hasTextModel: boolean;
  discuss: (post: FeedPost) => void;
  /** Opens the prompt panel that the page pulls back to reveal (mobile). Without it a dialog edits the prompt. */
  editPrompt?: () => void;
  /** Receives the run and schedule actions so the prompt panel can offer them. */
  tools?: MutableRefObject<FeedTools>;
  /** Changes after the prompt was saved elsewhere, to re-read the feed. */
  promptRevision?: number;
  /** The desktop page edits the prompt from a round button beside its title instead of the inline field. */
  promptInHeader?: boolean;
  /** The desktop post layout: symbol in the left margin, age and … at the top right, no rules between posts. */
  desktop?: boolean;
}) {
  const feed = useFeed();
  const viewport = useFeedScroll(feed.requestTail);
  const { posts, preferences, runs, status, schedule, scheduleError, loading, error, olderError, next, paging } = feed;
  const [editor, setEditor] = useState<"prompt" | "run" | "schedule" | "search">();
  const [notice, setNotice] = useState("");
  const [reasons, setReasons] = useState<ReadonlySet<string>>(() => new Set());
  // Each post locks only its own reaction while the request runs (iOS `pendingReactions`).
  const [pendingReactions, setPendingReactions] = useState<ReadonlySet<string>>(() => new Set());
  const [requestedReactions, setRequestedReactions] = useState<Record<string, FeedReaction | null>>({});
  const [image, setImage] = useState<{ url: string; title: string; source: HTMLElement }>();
  const [removing, setRemoving] = useState<FeedPost>();
  const [editing, setEditing] = useState<FeedPost>();
  const reacting = useRef(new Set<string>());
  const shares = useRef(new Set<string>());
  const preparing = status ? Boolean(status.refreshInProgress || status.activeRun && pendingRun(status.activeRun))
    : runs.some(pendingRun);
  const latest = status?.latestRun ?? runs.find((run) => !pendingRun(run));
  const canRun = Boolean(sessionID && hasTextModel);
  const hasSchedule = Boolean(schedule || scheduleError);
  const { reload } = feed;
  // Phone: a refresh that fails keeps the posts without any message, and a run that
  // publishes nothing says nothing. An empty feed that cannot be read shows the error until 重试 is tapped, which
  // shows the skeleton again. Older pages and actions keep their own line.
  const [retrying, setRetrying] = useState(false);
  useEffect(() => { if (!loading) setRetrying(false); }, [loading]);
  const blocked = Boolean(error) && !posts.length && !(retrying && loading);
  const shownNotice = error ? "" : olderError ? `暂时无法读取更早的${term.feed}。` : notice;
  const firstLoad = loading && !posts.length && (!error || retrying);
  useFeedSeen(viewport, posts, feed.markSeen);

  const savedPrompt = useRef(promptRevision);
  useEffect(() => {
    if (savedPrompt.current === promptRevision) return;
    savedPrompt.current = promptRevision;
    reload();
  }, [promptRevision, reload]);

  const openSearch = () => setEditor("search");
  // An explicit new edition of the current brief from the menus, also after a successful one.
  const regenerateNow = !preparing && status?.pendingBriefRevision === undefined && !feed.regenerating
    ? () => void regenerate() : undefined;
  if (tools) tools.current = { run: canRun ? () => setEditor("run") : undefined, schedule: hasSchedule ? openSchedule : undefined, search: openSearch, regenerate: regenerateNow, editPrompt: () => setEditor("prompt") };

  function retry() {
    setNotice("");
    if (error) setRetrying(true);
    if (!error && olderError) void feed.more();
    else reload();
  }

  /**
   * Saves one reaction value. The requested state shows at once (a positive one turns the heart red); a failure
   * falls back to the stored reaction. A temporary card has nothing to clear until a reaction saves it.
   */
  async function react(post: FeedPost, reaction: FeedReaction | null | undefined) {
    const signal = feed.signal();
    if (reaction === undefined || reacting.current.has(post.id) || !signal || signal.aborted) return;
    if (reaction === null && !post.reaction) return;
    reacting.current.add(post.id);
    tapHaptic();
    setPendingReactions((current) => new Set(current).add(post.id));
    setRequestedReactions((current) => ({ ...current, [post.id]: reaction }));
    try {
      await feed.performPostUpdate(post.id, signal, () => api.feedReaction(post.id, reaction, signal));
    } catch (failure) {
      if (!signal.aborted) {
        setNotice(post.temporary && failure instanceof APIError && failure.status === 404
          ? `这条临时${term.feed}可能已过期。` : `暂时无法保存${term.feed}反应。`);
      }
    } finally {
      reacting.current.delete(post.id);
      if (!signal.aborted) {
        setPendingReactions((current) => { const next = new Set(current); next.delete(post.id); return next; });
        setRequestedReactions((current) => { const next = { ...current }; delete next[post.id]; return next; });
      }
    }
  }

  async function regenerate() {
    if (!feed.regenerate) return;
    setNotice("");
    try { await feed.regenerate(); }
    catch (failure) { setNotice(errorMessage(failure)); }
  }

  async function share(post: FeedPost, trigger: HTMLButtonElement) {
    const signal = feed.signal();
    if (shares.current.has(post.id) || !signal || signal.aborted) return;
    shares.current.add(post.id);
    try {
      let delivery: Awaited<ReturnType<typeof sharePost>>;
      try { delivery = await sharePost(post, trigger); }
      catch (failure) { if (!signal.aborted) setNotice(errorMessage(failure)); return; }
      if (signal.aborted || !delivery) return;
      // Copying is a local action: only a hand-off to the system share sheet records a share (and may save a
      // temporary card). Whether anyone received it is not inferred.
      if (delivery === "copied") { setNotice(`已复制${term.feed}。`); return; }
      try {
        await feed.performPostUpdate(post.id, signal, () => api.shareFeedPost(post.id, signal));
      } catch (failure) {
        if (signal.aborted) return;
        if (failure instanceof APIError && failure.status === 404) {
          if (post.temporary) setNotice(`这条临时${term.feed}可能已过期。`);
        } else setNotice("已分享，暂时无法保存分享记录。");
      }
    } finally {
      shares.current.delete(post.id);
    }
  }

  function toggleReason(id: string) {
    setReasons((current) => {
      const next = new Set(current);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  }

  function openSchedule() {
    setEditor("schedule");
    void feed.readSchedule();
  }

  const line = "text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]";
  return <div ref={viewport} className="relative flex min-w-0 flex-col gap-[13px]">
    {preferences && !promptInHeader && <button type="button" aria-label={`编辑${term.feed}版块说明`} data-testid="feed-prompt"
      onClick={() => { tapHaptic(); if (editPrompt) editPrompt(); else setEditor("prompt"); }}
      className="flex min-h-12 w-full min-w-0 items-center rounded-full border border-[#e6e6e6] bg-white px-4 text-start text-[17px] text-[#101010]/70 dark:border-[#2a2a2a] dark:bg-[#323232] dark:text-[#f4f4f4]/70">
      <span className="min-w-0 truncate">{preferences.prompt}</span>
    </button>}
    {shownNotice && <div className="flex flex-col items-start gap-2" data-testid="feed-notice">
      <p role="status" className={line}>{shownNotice}</p>
      <button type="button" className="min-h-6 text-[17px] text-[#0264d4] dark:text-[#1493ff]" onClick={retry}>重试</button>
    </div>}
    {blocked && <div className="pt-[72px]"><PageLoadError prominent testID="feed-error" title={`${term.feed}暂时打不开`} message="加载失败，请重试。" retry={retry} /></div>}
    {firstLoad && <FeedSkeleton />}
    {!loading && !error && !posts.length && !preparing && !latest &&
      <p className="text-[15px] text-[#676c6c] dark:text-[#adadad]" data-testid="feed-empty">还没有{term.feed}。你可以在聊天中请助理准备一篇。</p>}
    {posts.length > 0 && <div className="flex flex-col">
      {posts.map((post, index) => <Fragment key={post.id}>
        {/* Rules run edge to edge between posts, as in the reference. */}
        {index > 0 && !desktop && <div aria-hidden="true" className="-mx-4 h-px bg-[#e6e6e6] dark:bg-[#2a2a2a]" />}
        <FeedRow post={post} first={index === 0} desktop={desktop}
          reaction={post.id in requestedReactions ? requestedReactions[post.id] : post.reaction} saving={pendingReactions.has(post.id)}
          expanded={reasons.has(post.id)} toggleReason={() => toggleReason(post.id)}
          react={(reaction) => void react(post, reaction)} share={(trigger) => void share(post, trigger)} discuss={sessionID ? () => discuss(post) : undefined}
          remove={!post.temporary ? () => setRemoving(post) : undefined}
          edit={!post.temporary && post.postRevision !== undefined ? () => setEditing(post) : undefined}
          move={!post.temporary && feed.canMove ? (step) => void feed.movePost(post.id, step).catch((failure) => setNotice(errorMessage(failure))) : undefined}
          movable={moveBounds(posts, post.id)}
          openImage={(url, source) => setImage({ url, title: post.title, source })} />
      </Fragment>)}
    </div>}
    {next ? <OlderSentinel key={next} paging={paging} more={() => void feed.more()} />
      : null}
    {/* As iOS `FeedImageViewer`: the picture grows out of its 14 px card and goes back into it. */}
    {image && <ImageHero src={image.url} thumbnail={image.url} label={image.title || `${term.feed}配图`} source={image.source} sourceCorner={14}
      onClosed={() => setImage(undefined)} />}
    {editing && feed.editPost && <EditPostDialog post={posts.find((item) => item.id === editing.id) ?? editing} save={feed.editPost} close={() => setEditing(undefined)} />}
    {removing && feed.deletePost && <DeletePostDialog post={removing} remove={feed.deletePost} close={() => setRemoving(undefined)} />}
    {editor === "schedule" && <ScheduleEditor schedule={schedule} loadError={scheduleError} read={feed.readSchedule}
      saved={feed.updateSchedule} close={() => setEditor(undefined)} signal={feed.signal()} />}
    {editor === "search" && feed.search && <FeedSearchDialog search={feed.search} age={(value) => feedAge(value)} close={() => setEditor(undefined)} />}
    <FeedPromptDialog open={editor === "prompt"} initial={preferences?.prompt ?? ""} close={() => setEditor(undefined)} save={async (value) => {
      const signal = feed.signal();
      if (!signal || signal.aborted) return;
      const preferences = await api.updateFeedPrompt(value, signal);
      if (!signal.aborted) feed.setPreferences(preferences);
    }} />
    {editor === "run" && <FeedEditor modelOverride={modelOverride} close={() => setEditor(undefined)} save={async (value, sourceUrl, id, model) => {
      const signal = feed.signal();
      if (!signal || signal.aborted || !sessionID) return;
      const run = await api.createFeedRun({ id, sessionId: sessionID, instruction: value, model, sourceUrl }, signal);
      if (!signal.aborted) { feed.rememberRun(run); setEditor(undefined); }
    }} />}
  </div>;
}

function pendingRun(run: { state: string }) {
  return run.state === "queued" || run.state === "running";
}

/**
 * Sends `seen` for a saved post once at least 60% of it stays on screen for a second while the page is shown.
 * Temporary Wire cards are skipped: seeing one must not save it to the timeline.
 */
function useFeedSeen(root: RefObject<HTMLDivElement | null>, posts: FeedPost[], markSeen?: (id: string) => void) {
  const send = useRef(markSeen);
  useEffect(() => { send.current = markSeen; }, [markSeen]);
  const ids = posts.filter((post) => !post.temporary).map((post) => post.id).join("\n");
  const enabled = Boolean(markSeen);
  useEffect(() => {
    const element = root.current;
    if (!enabled || !element || typeof IntersectionObserver === "undefined") return;
    const timers = new Map<string, number>();
    const visible = new Set<string>();
    function arm(id: string) {
      if (timers.has(id) || document.visibilityState !== "visible") return;
      timers.set(id, window.setTimeout(() => { timers.delete(id); if (visible.has(id)) send.current?.(id); }, 1000));
    }
    function disarm(id: string) {
      window.clearTimeout(timers.get(id));
      timers.delete(id);
    }
    const observer = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        const id = (entry.target as HTMLElement).dataset.feedPost;
        if (!id) continue;
        if (entry.isIntersecting && entry.intersectionRatio >= 0.6) { visible.add(id); arm(id); }
        else { visible.delete(id); disarm(id); }
      }
    }, { threshold: [0, 0.6] });
    function visibility() {
      if (document.visibilityState === "visible") visible.forEach(arm);
      else for (const id of [...timers.keys()]) disarm(id);
    }
    for (const article of element.querySelectorAll<HTMLElement>("[data-feed-post][data-temporary=false]")) observer.observe(article);
    document.addEventListener("visibilitychange", visibility);
    return () => {
      observer.disconnect();
      document.removeEventListener("visibilitychange", visibility);
      for (const timer of timers.values()) window.clearTimeout(timer);
    };
  }, [root, ids, enabled]);
}

/** Whether a saved post has a saved neighbour above and below to swap with. */
function moveBounds(posts: FeedPost[], id: string) {
  const saved = posts.filter((post) => !post.temporary);
  const index = saved.findIndex((post) => post.id === id);
  return { up: index > 0, down: index >= 0 && index < saved.length - 1 };
}

function EditPostDialog({ post, save, close }: {
  post: FeedPost;
  save: (post: FeedPost, change: { title?: string; body?: string }, operation: string) => Promise<void>;
  close: () => void;
}) {
  const [title, setTitle] = useState(post.title);
  const [body, setBody] = useState(post.body);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const retry = useRef<{ key: string; id: string }>(null);
  const change = { ...(title.trim() !== post.title ? { title: title.trim() } : {}), ...(body.trim() !== post.body ? { body: body.trim() } : {}) };
  const changed = Object.keys(change).length > 0;

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!changed || saving || !title.trim() || !body.trim()) return;
    const key = JSON.stringify([post.postRevision, change]);
    if (retry.current?.key !== key) retry.current = { key, id: newRequestID() };
    setSaving(true);
    setError("");
    try {
      await save(post, change, retry.current.id);
      close();
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setSaving(false);
    }
  }

  return <FormSheet title={`编辑${term.feed}`} description={`修改只影响这条${term.feed}的标题和正文。`} close={close} locked={saving} submit={(event) => void submit(event)} data-testid="feed-edit-dialog"
    action={{ label: saving ? "正在保存" : "保存", disabled: !changed || saving || !title.trim() || !body.trim(), testID: "feed-edit-save" }}>
    <FieldGroup>
      <Field><FieldLabel htmlFor="feed-edit-title">标题</FieldLabel>
        <Input id="feed-edit-title" value={title} maxLength={200} required disabled={saving} onChange={(event) => setTitle(event.target.value)} /></Field>
      <Field><FieldLabel htmlFor="feed-edit-body">正文</FieldLabel>
        <Textarea id="feed-edit-body" value={body} maxLength={12000} rows={8} required disabled={saving} onChange={(event) => setBody(event.target.value)} /></Field>
    </FieldGroup>
    {error && <Failure message={error} />}
  </FormSheet>;
}

function DeletePostDialog({ post, remove, close }: { post: FeedPost; remove: (id: string) => Promise<void>; close: () => void }) {
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  async function confirm() {
    setSaving(true);
    setError("");
    try {
      await remove(post.id);
      close();
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setSaving(false);
    }
  }
  return <ConfirmSheet title={`删除这条${term.feed}？`} message={`删除后它不会再出现在${term.feed}中，也不会再作为后续编发的反馈。`} action="删除" pending={saving} error={error}
    close={close} confirm={() => void confirm()} testID="feed-delete-confirm" />;
}

const weekdayTime = new Intl.DateTimeFormat("zh-CN", { weekday: "long", hour: "2-digit", minute: "2-digit", hour12: false });

/** The reference's short age label: 刚刚, 12分钟, 3小时, 2天, then the date. */
export function feedAge(value: string, now = Date.now()) {
  const at = Date.parse(value);
  if (!Number.isFinite(at)) return "";
  const seconds = Math.max(0, (now - at) / 1000);
  if (seconds < 60) return "刚刚";
  if (seconds < 3600) return `${Math.floor(seconds / 60)}分钟`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)}小时`;
  if (seconds < 7 * 86_400) return `${Math.floor(seconds / 86_400)}天`;
  return new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" }).format(at);
}

function sourceLink(post: FeedPost) {
  if (!post.sourceUrl) return;
  try {
    const url = new URL(post.sourceUrl);
    return (url.protocol === "https:" || url.protocol === "http:") && url.hostname ? url : undefined;
  } catch { return undefined; }
}

/**
 * One post (iOS `FeedScreen.postRow`): a tinted symbol tile; title, rich-text body, source host and the
 * picture at its own aspect ratio; then like, discuss, age and the “why” toggle. The toggle expands
 * “为什么推荐这条” in place and pushes the rows below; the post's menu appears only while it is expanded.
 */
function FeedRow({ post, first, desktop, reaction, saving, expanded, toggleReason, react, share, discuss, remove, edit, move, movable, openImage }: {
  post: FeedPost; first: boolean; desktop?: boolean; reaction: FeedReaction | null; saving: boolean; expanded: boolean;
  toggleReason: () => void; react: (reaction: FeedReaction | null | undefined) => void;
  share: (trigger: HTMLButtonElement) => void; discuss?: () => void; remove?: () => void;
  edit?: () => void; move?: (step: -1 | 1) => void; movable: { up: boolean; down: boolean };
  openImage: (url: string, source: HTMLElement) => void;
}) {
  const source = sourceLink(post);
  // As iOS: any picture on this service, not only chat artifacts.
  const image = feedImageSource(post.imageUrl, window.location.origin);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 60_000);
    return () => window.clearInterval(timer);
  }, []);
  const reason = <div className={cn("grid motion-safe:transition-[grid-template-rows,opacity] motion-safe:duration-[480ms] motion-safe:ease-[cubic-bezier(0.25,1,0.5,1)]",
    expanded ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0")}>
    <div className="min-h-0 overflow-clip" inert={!expanded}>
      <section aria-label="为什么推荐这条" className="flex flex-col gap-1 pt-3">
        <div className="flex items-center justify-between gap-2">
          <h3 className="text-[16px] font-semibold">为什么推荐这条</h3>
          {!desktop && <PostMenu share={share} remove={remove} edit={edit} move={move} movable={movable} />}
        </div>
        {post.why && <div data-selectable=""><InlineMarkdown text={post.why} className="text-[16px] leading-[21px] text-[#676c6c] dark:text-[#adadad]" /></div>}
        <p className="text-[16px] text-[#676c6c] dark:text-[#adadad]">{weekdayTime.format(new Date(post.publishedAt))}</p>
      </section>
    </div>
  </div>;
  if (desktop) {
    // Desktop: a 36 pt symbol 14 pt into a 64 pt left margin; 18/26 semibold title with the age
    // (13 pt grey, “11小时前”) and a 36 pt … at the top right; 16/21 body; 40 pt like and 讨论 at the bottom; no rules.
    const age = feedAge(post.publishedAt, now);
    return <article data-feed-post={post.id} data-temporary={post.temporary === true}
      className="relative -mx-4 flex min-w-0 flex-col px-4 pt-4 pb-3 md:-mx-16 md:px-16">
      <CatalogIcon name={post.icon} kind="feed" desktop />
      <div className="flex min-w-0 items-start gap-1">
        <h2 data-selectable="" className="min-w-0 flex-1 text-[18px] leading-[26px] font-semibold wrap-anywhere">{post.title}</h2>
        <span className="mt-0.5 shrink-0 text-[13px] leading-[18px] tabular-nums text-[#696a6d] dark:text-[#a5a5a8]">{age === "刚刚" || /\d月/.test(age) ? age : `${age}前`}</span>
        <DesktopPostMenu reasonOpen={expanded} toggleReason={post.why?.trim() ? toggleReason : undefined} remove={remove} />
      </div>
      <MessageMarkdown data-selectable="" text={post.body} className="mt-[3px] text-[16px] leading-[21px]" />
      {source && <a href={source.href} target="_blank" rel="noreferrer noopener" className="self-start text-[16px] text-[#3266ce] dark:text-[#5b9dff]">{source.hostname}</a>}
      {image && <PostImage url={image} open={(trigger) => openImage(image, trigger)} />}
      {reason}
      <div className="-ms-2 mt-[11px] flex h-10 items-center">
        <ReactionControl postID={post.id} reaction={reaction} saving={saving} temporary={post.temporary === true} react={react} compact />
        <button type="button" disabled={!discuss} onClick={discuss} data-testid={`feed-discuss-${post.id}`}
          className="flex h-10 items-center gap-[5px] rounded-full px-[11px] text-[16px] hover:bg-black/[0.05] disabled:opacity-40 dark:hover:bg-white/10">
          {/* Desktop: the speech bubble, 16.5 pt of ink; the button is 78 pt wide. */}
          <DesktopIcon name="chat" size={19} /> 讨论
        </button>
      </div>
    </article>;
  }
  return <article data-feed-post={post.id} data-temporary={post.temporary === true}
    className={cn("flex min-w-0 items-start gap-3.5 pb-1", first ? "pt-1.5" : "pt-4")}>
    <CatalogIcon name={post.icon} kind="feed" />
    <div className="flex min-w-0 flex-1 flex-col gap-1">
      <h2 data-selectable="" className="text-[17px] leading-[22px] font-semibold wrap-anywhere">{post.title}</h2>
      <MessageMarkdown data-selectable="" text={post.body} className="text-[16px] leading-[21px]" />
      {source && <a href={source.href} target="_blank" rel="noreferrer noopener" className="self-start text-[16px] text-[#0264d4] dark:text-[#1493ff]">{source.hostname}</a>}
      {image && <PostImage url={image} open={(trigger) => openImage(image, trigger)} />}
      {reason}
      <div className="-ms-3 -me-2 flex min-h-11 items-center">
        <ReactionControl postID={post.id} reaction={reaction} saving={saving} temporary={post.temporary === true} react={react} />
        {/* As iOS: 21 pt heart and bubble with about 18 pt of air between them; the heart keeps its 44 pt target. */}
        <button type="button" disabled={!discuss} onClick={discuss} data-testid={`feed-discuss-${post.id}`}
          className="ms-1.5 flex min-h-11 items-center gap-1 ps-0 pe-1.5 text-[16px] disabled:opacity-40">
          <Glyph name="tab.chat" size={21} /> 讨论
        </button>
        <span className="ms-auto text-[15px] tabular-nums text-[#676c6c] dark:text-[#adadad]">{feedAge(post.publishedAt, now)}</span>
        <button type="button" aria-label="帖子来源" aria-expanded={expanded} data-testid={`feed-info-${post.id}`} onClick={toggleReason}
          className="grid h-11 w-9 place-items-center">
          <Glyph name={expanded ? "info.fill" : "info"} size={24} />
        </button>
      </div>
    </div>
  </article>;
}

/**
 * The post picture at its full aspect ratio (iOS `scaledToFit`). A grey placeholder holds its place while
 * it loads; a picture that fails to load leaves no gap. A tap lifts it out of the card (`ImageHero`).
 */
function PostImage({ url, open }: { url: string; open: (trigger: HTMLElement) => void }) {
  const [state, setState] = useState<"loading" | "ready" | "failed">("loading");
  if (state === "failed") return null;
  return <button type="button" aria-label="查看大图" onClick={(event) => open(event.currentTarget)} disabled={state !== "ready"}
    className={cn("relative mt-3 block w-full overflow-hidden rounded-[14px]", state === "loading" && "min-h-[170px] bg-[#eaeaec] dark:bg-[#1f1f1f]")}>
    <img src={url} alt="" loading="lazy" onLoad={() => setState("ready")} onError={() => setState("failed")}
      className={cn("block h-auto w-full", state === "loading" && "invisible absolute")} />
  </button>;
}

/**
 * The heart. A tap likes an empty post and clears any reaction; a long press or right click opens the reaction menu
 * (很喜欢, 喜欢, 不喜欢, 清除), as on iOS. Like and love draw the red heart; dislike a struck-through grey one.
 */
function ReactionControl({ postID, reaction, saving, temporary, react, compact = false }: {
  postID: string; reaction: FeedReaction | null; saving: boolean; temporary: boolean;
  react: (reaction: FeedReaction | null | undefined) => void;
  /** Desktop: a 40 pt target with a 22 pt heart. */
  compact?: boolean;
}) {
  const positive = positiveReaction(reaction);
  return <PressMenu label="回应" lift="capsule" disabled={saving} items={<>
    {reactionChoices.map(({ value, label }) => <ContextMenu.Item key={value} className={pressMenuRow} data-testid={`feed-reaction-${value}-${postID}`}
      onSelect={() => react(pickReaction(reaction, value))}>
      <span aria-hidden="true" className="grid w-5 place-items-center">{reaction === value ? <Check className="size-[18px]" strokeWidth={2.2} /> : reactionIcons[value]}</span>{label}
    </ContextMenu.Item>)}
    {reaction && !temporary && <ContextMenu.Item className={pressMenuRow} onSelect={() => react(null)}>
      <span aria-hidden="true" className="grid w-5 place-items-center"><Glyph name="close" size={18} /></span>清除
    </ContextMenu.Item>}
  </>}>
    <button type="button" aria-label={reactionLabel(reaction)} aria-pressed={positive} disabled={saving}
      aria-description={saving ? "正在保存" : undefined} data-reaction={reaction ?? "none"} data-testid={`feed-like-${postID}`}
      onClick={() => react(tapReaction(reaction))}
      className={cn("relative grid place-items-center disabled:cursor-default", pressable, compact ? "size-10 rounded-full hover:bg-black/[0.05] dark:hover:bg-white/10" : "size-11",
        positive ? "text-[#fb4657]" : reaction === "dislike" ? "text-[#676c6c] dark:text-[#adadad]" : "text-[#101010] dark:text-[#f4f4f4]")}>
      {reaction === "dislike" ? <HeartOff className="size-5" strokeWidth={1.8} />
        : <Glyph name={positive ? "heart.fill" : "heart"} size={compact ? 22 : 21} />}
    </button>
  </PressMenu>;
}

/** iOS `FeedReactionChoice`: heart.circle.fill, heart.fill, heart.slash. */
const reactionIcons: Record<FeedReaction, ReactNode> = {
  love: <span className="grid size-[19px] place-items-center rounded-full bg-current"><Glyph name="heart.fill" size={13} className="text-white dark:text-[#262626]" /></span>,
  like: <Glyph name="heart.fill" size={20} />,
  dislike: <HeartOff className="size-[18px]" strokeWidth={1.8} />,
};

/** The desktop post menu (224 pt wide, 36 pt rows): 为什么推荐这条, then a red 删除. */
function DesktopPostMenu({ reasonOpen, toggleReason, remove }: { reasonOpen: boolean; toggleReason?: () => void; remove?: () => void }) {
  if (!toggleReason && !remove) return null;
  return <DropdownMenu.Root modal={false}>
    <DropdownMenu.Trigger asChild>
      <button type="button" aria-label={`${term.feed}单元选项`} className="-me-2 -mt-2 grid size-9 shrink-0 place-items-center rounded-full text-[#696a6d] hover:bg-black/[0.05] data-[state=open]:bg-black/[0.05] dark:text-[#a5a5a8] dark:hover:bg-white/10 dark:data-[state=open]:bg-white/10">
        <Glyph name="more" size={20} />
      </button>
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4} aria-label={`${term.feed}单元选项`}
        className="z-40 w-[224px] rounded-[16px] border border-black/5 bg-white p-1.5 text-[14px] shadow-[0_4px_12px_#1111121f,0_6px_24px_#11111214] motion-safe:animate-[sprout-menu-in_150ms_cubic-bezier(.15,1,.4,1)] dark:border-white/10 dark:bg-[#2a2a2c]">
        {toggleReason && <DropdownMenu.Item onSelect={toggleReason} className="flex h-9 cursor-default items-center gap-2.5 rounded-[10px] px-2.5 outline-none data-highlighted:bg-black/5 dark:data-highlighted:bg-white/10">
          <Glyph name="info" size={18} />{reasonOpen ? "收起推荐理由" : "为什么推荐这条"}
        </DropdownMenu.Item>}
        {remove && <>
          {toggleReason && <DropdownMenu.Separator className="mx-2 my-1 h-px bg-black/10 dark:bg-white/10" />}
          <DropdownMenu.Item onSelect={remove} data-testid="feed-delete" className="flex h-9 cursor-default items-center gap-2.5 rounded-[10px] px-2.5 text-[#e5484d] outline-none data-highlighted:bg-black/5 dark:text-[#ff6369] dark:data-highlighted:bg-white/10">
            <Glyph name="trash" size={18} />删除
          </DropdownMenu.Item>
        </>}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}

/**
 * The expanded post's menu: share; for a saved post also edit, move up or down by one place, and delete, each
 * shown only when the service supports it.
 */
function PostMenu({ remove }: {
  share: (trigger: HTMLButtonElement) => void; remove?: () => void;
  edit?: () => void; move?: (step: -1 | 1) => void; movable?: { up: boolean; down: boolean };
}) {
  // The … appears once the reason is expanded and its menu holds only a red 删除.
  if (!remove) return null;
  return <DropdownMenu.Root modal={false}>
    <DropdownMenu.Trigger asChild>
      <button type="button" aria-label="更多操作" className="-me-[11px] grid h-8 w-11 place-items-center text-[#676c6c] dark:text-[#adadad]">
        <Glyph name="more" size={22} />
      </button>
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={6} className="sprout-menu z-40 min-w-36 rounded-[22px] border border-black/8 bg-white/95 p-1.5 text-[15px] shadow-lg backdrop-blur-lg dark:border-white/12 dark:bg-[#262626]/95">
        <DropdownMenu.Item onSelect={remove} data-testid="feed-delete"
          className="flex h-11 cursor-default items-center gap-2.5 rounded-2xl px-3 text-[#fb4657] outline-none data-highlighted:bg-[#eeeef0] dark:data-highlighted:bg-[#2c2c2e]">
          <Glyph name="trash" size={22} /> 删除
        </DropdownMenu.Item>
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}

async function sharePost(post: FeedPost, trigger: HTMLButtonElement) {
  const source = post.sourceUrl && /^https?:\/\//i.test(post.sourceUrl) ? post.sourceUrl : undefined;
  const data = { title: post.title, text: post.body, url: source };
  if (typeof navigator.share === "function" && (!navigator.canShare || navigator.canShare(data))) {
    try {
      await navigator.share(data);
      return "shared";
    } catch (failure) {
      if (failure instanceof DOMException && failure.name === "AbortError") return;
    }
  }
  const text = [post.title, post.body, source].filter(Boolean).join("\n\n");
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return "copied";
    }
  } catch { /* Try the native copy operation on older and local-network browsers. */ }
  const field = document.createElement("textarea");
  field.readOnly = true;
  field.value = text;
  field.className = "fixed start-0 top-0 size-px opacity-0";
  (trigger.closest('[role="dialog"]') ?? document.body).append(field);
  field.select();
  try {
    if (!document.execCommand("copy")) throw new Error(`无法复制${term.feed}，请检查剪贴板权限。`);
    return "copied";
  } finally {
    field.remove();
    trigger.focus({ preventScroll: true });
  }
}

/** 生成动态: a one-off post on a topic. The feed prompt has its own dialog (`FeedPromptDialog`). */
function FeedEditor({ modelOverride, close, save }: {
  modelOverride?: string; close: () => void;
  save: (value: string, sourceUrl: string | undefined, id: string, model?: string) => Promise<void>;
}) {
  const [value, setValue] = useState("");
  const [source, setSource] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const retry = useRef<{ key: string; id: string; model?: string }>(null);

  async function submit(event: FormEvent) {
    event.preventDefault();
    const text = value.trim();
    const link = source.trim();
    if (!text || saving) return;
    if (link && !/^https?:\/\//i.test(link)) { setError("请输入 HTTP 或 HTTPS 来源链接。"); return; }
    const key = JSON.stringify([text, link]);
    if (retry.current?.key !== key) retry.current = { key, id: newRequestID(), model: modelOverride };
    setSaving(true);
    setError("");
    try {
      await save(text, link || undefined, retry.current.id, retry.current.model);
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setSaving(false);
    }
  }

  return <FormSheet title={`生成${term.feed}`} description="告诉助理这次想关注的主题。" note close={close} locked={saving} submit={(event) => void submit(event)}
    action={{ label: "生成", disabled: !value.trim() || saving }}>
    <FieldGroup>
      <Field><FieldLabel htmlFor="feed-instruction">主题</FieldLabel>
        <Textarea id="feed-instruction" value={value} onChange={(event) => setValue(event.target.value)} maxLength={4000} rows={4} required /></Field>
      <Field><FieldLabel htmlFor="feed-source">来源链接（可选）</FieldLabel>
        <Input type="url" id="feed-source" value={source} onChange={(event) => setSource(event.target.value)} /></Field>
    </FieldGroup>
    {error && <Failure message={error} />}
  </FormSheet>;
}

/**
 * There is no "older" button: the next page loads as the end of the list comes into view (400 px early), with a
 * spinner while it reads. Each page gets a fresh sentinel (keyed by its cursor), so a short page that leaves the
 * end in view reads on. Keyboard and screen-reader users keep an explicit button.
 */
function OlderSentinel({ paging, more }: { paging: boolean; more: () => void }) {
  const node = useRef<HTMLDivElement>(null);
  const latest = useRef(more);
  latest.current = more;
  useEffect(() => {
    const target = node.current;
    if (!target || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) latest.current();
    }, { rootMargin: "0px 0px 400px 0px" });
    observer.observe(target);
    return () => observer.disconnect();
  }, []);
  return <div ref={node} data-testid="feed-older" className="flex min-h-11 items-center justify-center">
    {paging ? <span role="status" className="sr-only">正在加载更早的{term.feed}</span>
      : <button type="button" onClick={latest.current} className="sr-only focus:not-sr-only focus:text-[15px] focus:text-[#0264d4] dark:focus:text-[#1493ff]">更早的{term.feed}</button>}
  </div>;
}
