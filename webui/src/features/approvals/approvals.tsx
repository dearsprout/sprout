import { Globe, Settings, SquareTerminal, Wrench } from "@/components/ui/icons";
import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { PanelCenteredEmpty } from "@/components/ui/panel-states";
import { APIError, api, observeConversationEvents } from "@/client/api";
import type { Approval, ApprovalDecision, ApprovalList, ApprovalStatus } from "@/client/api";
import { errorMessage } from "@/client/format";
import { BottomSheet, Spinner } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { chatSource } from "@/features/activity/chat-source";
import { usePanelRecords } from "@/features/activity/use-panel-records";
import { commandDecisions, commandScope } from "./exec";
import { cn } from "@/lib/utils";
import { term } from "@/lib/skin-theme";

const statusLabels: Record<ApprovalStatus, string> = {
  pending: "待审批",
  approved: "已允许",
  denied: "已拒绝",
  expired: "已过期",
  consumed: "已用于本次执行",
  revoked: "已撤销",
};

/** Display order: the narrowest allow first, deny last. Only what the service offers is shown. */
const decisionOrder: ApprovalDecision[] = ["allow_once", "allow_for_this_task", "allow_all_web_access_for_this_task", "allow_always", "deny"];
const widening = new Set<ApprovalDecision>(["allow_for_this_task", "allow_all_web_access_for_this_task", "allow_always"]);

/** The site the browser wants, as a host (scheme and default port dropped). */
function siteName(origin: string) {
  try {
    const url = new URL(origin);
    return url.host || origin;
  } catch {
    return origin;
  }
}

/** The offered answers in plain wording (as iOS `ApprovalDecisionButtons`). */
function offeredDecisions(item: Approval) {
  const offered = commandDecisions(item, decisionOrder);
  const scoped = offered.some((id) => widening.has(id));
  const title = (id: ApprovalDecision) => {
    switch (id) {
      case "allow_once": return scoped || wholeRequest(item) ? "允许一次" : "允许";
      case "allow_for_this_task": return "本次任务内允许";
      case "allow_all_web_access_for_this_task": return "本次任务内允许所有网站";
      case "allow_always": return `始终允许${siteName(item.origin)}`;
      default: return "拒绝";
    }
  };
  return offered.map((id) => ({ id, title: title(id) }));
}

/** A command, or a change to the assistant itself: its full text is shown before it is answered. */
const wholeRequest = (item: Approval) => item.category === "exec" || item.category === "instance";

/** Permission pages read standing website rules and task grants again after an answer changed them. */
export const permissionsChanged = "sprout-permissions-changed";
function announce(decision: ApprovalDecision) {
  if (widening.has(decision)) window.dispatchEvent(new CustomEvent(permissionsChanged));
}

function approvalOrigin({ category, origin }: Approval) {
  if (category === "exec") return "本机命令";
  if (category === "instance") return "助理设置";
  if (category === "connectors") {
    return origin === origin.trim() && /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/.test(origin)
      ? `连接器 · ${origin}` : "连接器";
  }
  try {
    const value = new URL(origin);
    if ((value.protocol === "https:" || value.protocol === "http:") && !value.username && !value.password) return value.origin;
  } catch { /* A historical row may have no displayable origin. */ }
  return "来源未知";
}

function hasExpired(item: Approval) {
  const expiry = Date.parse(item.expiresAt);
  return !Number.isFinite(expiry) || expiry <= Date.now();
}

function approvalUpdate(value: unknown): Approval | undefined {
  if (!value || typeof value !== "object") return;
  const item = value as Partial<Approval>;
  if (typeof item.id === "string" && typeof item.sessionId === "string" &&
      typeof item.revision === "number" && Number.isSafeInteger(item.revision) && item.revision > 0 &&
      item.status && Object.hasOwn(statusLabels, item.status) && Array.isArray(item.allowedDecisions) &&
      typeof item.origin === "string" && typeof item.summary === "string" &&
      typeof item.expiresAt === "string" && typeof item.updatedAt === "string") return item as Approval;
}

/** The approvals of one chat, for its cards and for the request opened from it. */
function useApprovals(sessionID?: string, approvalID?: string) {
  const controller = useRef<AbortController>(null);
  const [view, setView] = useState<{ sessionID: string; data: ApprovalList }>();
  const [knownDetail, setKnownDetail] = useState<Approval>();
  const [error, setError] = useState("");
  const scoped = view?.sessionID === sessionID ? view?.data : undefined;
  const detail = knownDetail?.id === approvalID && knownDetail?.sessionId === sessionID ? knownDetail : undefined;

  // Detail can outlive the recent page that happened to contain it.
  const rememberDetail = useCallback((item: Approval) => {
    if (item.id !== approvalID || item.sessionId !== sessionID) return;
    setKnownDetail((old) => {
      if (old?.id !== item.id || old.sessionId !== item.sessionId) return item;
      const expiredAtSameRevision = item.revision === old.revision && old.status === "pending" && item.status === "expired";
      return item.revision > old.revision || expiredAtSameRevision ? item : old;
    });
  }, [approvalID, sessionID]);

  const refresh = useCallback(async () => {
    if (!sessionID) return;
    controller.current?.abort();
    const request = new AbortController();
    controller.current = request;
    try {
      const data = await api.approvals({ sessionID, signal: request.signal });
      if (request.signal.aborted) return;
      const selected = [...data.pending, ...data.recent].find((item) => item.id === approvalID);
      if (selected) rememberDetail(selected);
      setView({ sessionID, data });
      setError("");
    } catch (failure) {
      if (request.signal.aborted) return;
      setError(failure instanceof APIError && failure.status === 404 ? "当前会话的审批记录不可用。" : errorMessage(failure));
    }
  }, [approvalID, rememberDetail, sessionID]);

  useEffect(() => {
    if (!sessionID) return;
    let timer: number | undefined;
    const loadSoon = () => {
      if (timer === undefined) timer = window.setTimeout(() => { timer = undefined; void refresh(); }, 75);
    };
    setError("");
    void refresh();
    const stop = observeConversationEvents(sessionID, (event) => {
      if (event.type === "approval.updated" && typeof event.data === "object" && event.data
          && "sessionId" in event.data && event.data.sessionId === sessionID) {
        if (approvalID) {
          const saved = approvalUpdate(event.data);
          if (saved) rememberDetail(saved);
        }
        loadSoon();
      }
    }, (connected) => { if (connected) loadSoon(); });
    window.addEventListener("online", loadSoon);
    return () => {
      stop();
      controller.current?.abort();
      window.clearTimeout(timer);
      window.removeEventListener("online", loadSoon);
    };
  }, [approvalID, refresh, rememberDetail, sessionID]);

  useExpiry(scoped, detail, refresh);
  return { data: scoped, detail, error, refresh, rememberDetail };
}

/** Reads again when the nearest request or unused permission reaches its deadline. */
function useExpiry(list: ApprovalList | undefined, detail: Approval | undefined, refresh: () => Promise<void>) {
  const [expiryCheck, setExpiryCheck] = useState(0);
  useEffect(() => {
    const now = Date.now();
    const items = [...(list?.pending ?? []), ...(list?.recent ?? [])];
    if (detail) items.push(detail);
    const deadlines = items.flatMap((item) => {
      if (item.status === "pending") return [item.expiresAt];
      return item.status === "approved" && item.dispatchExpiresAt ? [item.dispatchExpiresAt] : [];
    });
    const nearest = Math.min(...deadlines.map(Date.parse).filter((at) => at > now));
    if (!Number.isFinite(nearest)) return;
    const id = window.setTimeout(() => {
      setExpiryCheck((previous) => previous + 1);
      void refresh();
    }, nearest - now + 50);
    return () => window.clearTimeout(id);
  }, [detail, list, refresh, expiryCheck]);
}

const historyEvents = ["approval.updated", "session.renamed", "session.deleted"] as const;

/** `page` below what is shown; the requests that wait come whole with every page. */
export function appendApprovals(shown: ApprovalList, page: ApprovalList): ApprovalList {
  const known = new Set(shown.recent.map((item) => item.id));
  return { ...shown, pending: page.pending, recent: [...shown.recent, ...page.recent.filter((item) => !known.has(item.id))], nextCursor: page.nextCursor };
}

async function readHistory(signal: AbortSignal, shown?: ApprovalList) {
  let list = await api.approvals({ signal });
  while (list.nextCursor && list.recent.length < (shown?.recent.length ?? 0)) {
    list = appendApprovals(list, await api.approvals({ signal, cursor: list.nextCursor }));
  }
  return list;
}

/** The approvals of every chat, for the panel. */
function useApprovalHistory() {
  const { data, error, refresh, show, latest } = usePanelRecords<ApprovalList>("approvals", historyEvents, readHistory);
  const [pageError, setPageError] = useState("");
  const [readingMore, setReadingMore] = useState(false);
  const [paged, setPaged] = useState(false);
  useExpiry(data, undefined, refresh);

  async function loadMore(before: string) {
    if (readingMore) return;
    setReadingMore(true);
    setPageError("");
    try {
      const page = await api.approvals({ cursor: before });
      // The list may have been read again meanwhile; its own cursor counts.
      if (latest.current?.nextCursor !== before) return;
      show(appendApprovals(latest.current, page));
      setPaged(true);
    } catch {
      setPageError("暂时无法读取更多记录。");
    } finally {
      setReadingMore(false);
    }
  }
  return { data, error, pageError, paged, readingMore, refresh, loadMore };
}

/**
 * Pending approvals stay at the bottom of the transcript as cards until they are answered, like iOS. The card is
 * white, 24 px corners; an icon and a bold question, an explanation, a grey detail box, a
 * hairline, then full-width 36 px answers 10 px apart, the first as the blue gradient. Only the answers the service
 * offers are shown, nothing preselected. While one is submitted the buttons dim; a 409 or an unconfirmed result
 * re-reads the list and is never retried; a 404 drops the stale card on that re-read.
 */
export function PendingApprovals({ sessionID, mobile, open, assistantName = "Sprout" }: {
  sessionID?: string; mobile: boolean; open: (id: string) => void; assistantName?: string;
}) {
  const { data, error, refresh } = useApprovals(sessionID);
  const [submitting, setSubmitting] = useState<string>();
  const [notice, setNotice] = useState<{ id: string; message: string }>();
  const busy = useRef(false);
  const pending = data?.pending.filter((item) => !hasExpired(item)) ?? [];
  if (!pending.length && !error) return null;

  async function decide(item: Approval, decision: ApprovalDecision) {
    if (!sessionID || error || busy.current || item.sessionId !== sessionID || item.status !== "pending" || hasExpired(item)
        || !item.allowedDecisions.includes(decision)) return;
    busy.current = true;
    setSubmitting(item.id);
    setNotice(undefined);
    try {
      await api.decideApproval(item.id, sessionID, item.revision, decision);
      announce(decision);
    } catch (failure) {
      const status = failure instanceof APIError ? failure.status : undefined;
      if (status === 404) return;
      setNotice({ id: item.id, message: status === 409 ? "这条申请已变化或已过期，请核对最新状态。"
        : status === undefined || status >= 500 ? "未能确认决定是否已保存。请查看最新状态，不要重复操作。" : errorMessage(failure) });
    } finally {
      await refresh();
      busy.current = false;
      setSubmitting(undefined);
    }
  }

  const keep = (event: React.MouseEvent) => { if (mobile && event.button === 0) event.preventDefault(); };
  return <section aria-label="此会话的待审批操作" className="flex w-full max-w-[520px] flex-col gap-2 self-start">
    {error && <><Failure message={error} /><Button type="button" variant="quiet" onClick={() => void refresh()}>重新读取审批申请</Button></>}
    {pending.map((item) => {
      const command = item.category === "exec";
      const instance = item.category === "instance";
      const website = item.category === "websites";
      const site = siteName(item.origin);
      const options = offeredDecisions(item);
      const primary = options.find((option) => option.id !== "deny")?.id;
      const active = submitting === item.id;
      const rows: [string, string][] = command ? [["命令", item.summary]] : instance ? [["详情", item.summary]] : website ? [["网站", site]] : item.category === "connectors" ? [["连接器", item.origin]] : item.origin ? [["来源", item.origin]] : [];
      return <article key={item.id} data-testid={`approval-card-${item.id}`} aria-busy={active || undefined}
        className="flex min-w-0 flex-col rounded-[24px] bg-white px-4 pt-[22px] pb-2.5 shadow-[0_6px_20px_#00000014] motion-safe:animate-[sprout-sheet-in_320ms_cubic-bezier(0.2,0.9,0.3,1)] dark:bg-[#323232]">
        <div className="flex min-w-0 items-start gap-3">
          <Glyph name="approval" size={24} className="shrink-0" />
          <h3 className="min-w-0 text-[17px] leading-6 font-semibold whitespace-pre-wrap wrap-anywhere">{command ? `允许${assistantName}在本机执行这条命令？` : website ? `允许${assistantName}访问${site}？` : instance && item.title ? `${item.title}？` : item.summary}</h3>
        </div>
        {wholeRequest(item) && item.explanation && <p className="mt-3.5 text-[17px] leading-6 wrap-anywhere">{item.explanation}</p>}
        {command && <p className="mt-3.5 text-sm leading-5 text-stone-600 dark:text-[#adadad]">{commandScope}</p>}
        {website && <p className="mt-3.5 text-[17px] leading-6 wrap-anywhere">{recordDetail(item)}</p>}
        {rows.length > 0 && <button type="button" data-keep-composer-focused onMouseDown={keep} onClick={() => open(item.id)}
          className="mt-3.5 grid grid-cols-[auto_minmax(0,1fr)] gap-x-[18px] gap-y-1 rounded-2xl bg-[#f2f2f4] px-3 py-2.5 text-start text-[15px] leading-5 dark:bg-[#262626]">
          {rows.map(([label, value]) => <Fragment key={label}><span className="text-[#676c6c] dark:text-[#adadad]">{label}</span><span className={cn("wrap-anywhere", command && "font-mono whitespace-pre-wrap")}>{value}</span></Fragment>)}
        </button>}
        <div aria-hidden="true" className="-mx-4 mt-4 h-px bg-black/8 dark:bg-white/12" />
        <div className={cn("mt-3 flex flex-col gap-2.5 motion-safe:transition-opacity", active && "opacity-50")}>
          {options.map((option) => <button key={option.id} type="button" disabled={Boolean(submitting) || Boolean(error)} data-keep-composer-focused onMouseDown={keep}
            data-testid={`approval-card-${option.id}`} onClick={() => void decide(item, option.id)}
            className={cn("min-h-9 rounded-full px-4 text-[17px] font-medium disabled:cursor-default",
              option.id === primary ? "bg-linear-to-r from-[#0063d3] to-[#4253e3] text-white"
                : "bg-[#eaeaec] text-[#101010] dark:bg-[#1f1f1f] dark:text-[#f4f4f4]")}>
            {option.title}
          </button>)}
        </div>
        {notice?.id === item.id && <div className="mt-2"><Failure message={notice.message} /></div>}
      </article>;
    })}
  </section>;
}

/** Answers a request of the open chat and says what became of the answer. */
function useDecision(sessionID: string | undefined, blocked: boolean, refresh: () => Promise<void>, saved?: (item: Approval) => void) {
  const [failure, setFailure] = useState<{ approvalID: string; revision: number; decision: ApprovalDecision; message: string; uncertain: boolean }>();
  const [active, setActive] = useState("");
  const busy = useRef(false);

  async function decide(item: Approval, decision: ApprovalDecision) {
    if (!sessionID || item.sessionId !== sessionID || busy.current || blocked || item.status !== "pending"
        || hasExpired(item) || !item.allowedDecisions.includes(decision)) return;
    busy.current = true;
    setActive(item.id);
    setFailure(undefined);
    try {
      const answered = await api.decideApproval(item.id, sessionID, item.revision, decision);
      saved?.(answered);
      announce(decision);
    } catch (problem) {
      const status = problem instanceof APIError ? problem.status : undefined;
      const uncertain = status === undefined || status >= 500;
      setFailure({
        approvalID: item.id, revision: item.revision, decision, uncertain,
        message: status === 409 ? "这条申请已变化或已过期。请查看最新状态。"
          : uncertain ? "未能确认决定是否已保存。请查看最新状态。" : errorMessage(problem),
      });
    } finally {
      await refresh();
      setActive("");
      busy.current = false;
    }
  }

  /** Nothing once a later read shows that the unconfirmed answer was saved. */
  const failureOf = (item: Approval) => failure?.approvalID === item.id
    && !(failure.uncertain && item.revision > failure.revision && item.decision === failure.decision) ? failure.message : "";
  return { decide, failureOf, disabled: Boolean(active || blocked) };
}

/** One request of the open chat, as the record sheet. */
export function ApprovalDialog({ sessionID, approvalID, close }: { sessionID: string; approvalID: string; close: () => void }) {
  const { data, detail, error, refresh, rememberDetail } = useApprovals(sessionID, approvalID);
  const { decide, failureOf, disabled } = useDecision(sessionID, Boolean(error), refresh, rememberDetail);
  return <ApprovalRecordSheet item={detail} error={error} retry={() => void refresh()} missing={Boolean(data) && !detail}
    notice={detail ? failureOf(detail) : ""} disabled={disabled} decide={(item, decision) => void decide(item, decision)} close={close} />;
}

/** The panel's 审批: the requests and records of every chat. A request is answered in the chat that made it; from another chat it only leads there. */
export function ApprovalsPanel({ sessionID, openChat, mobile = false }: { sessionID?: string; openChat: (id: string) => boolean; mobile?: boolean }) {
  const [opened, setOpened] = useState<Approval>();
  const { data, error, pageError, paged, readingMore, refresh, loadMore } = useApprovalHistory();
  const { decide, failureOf, disabled } = useDecision(sessionID, Boolean(error), refresh);
  const [unopened, setUnopened] = useState("");
  const pending = data?.pending ?? [];
  const recent = data?.recent ?? [];
  const noticeOf = (item: Approval) => failureOf(item) || (unopened === item.id ? "暂时无法打开这个聊天。" : "");
  const answers = (item: Approval, desktop = false) => item.sessionId === sessionID
    ? <DecisionButtons item={item} disabled={disabled} decide={decide} desktop={desktop} />
    : currentStatus(item) === "pending" && <button type="button" data-testid="approval-open-chat" onClick={() => setUnopened(openChat(item.sessionId) ? "" : item.id)}
      className={cn("min-h-9 rounded-full bg-black/7 px-4 font-medium active:opacity-80 dark:bg-white/12", desktop ? "text-[14px] hover:opacity-90" : "text-[17px]")}>前往处理</button>;

  if (data && !pending.length && !recent.length && !error) {
    return mobile ? <PanelCenteredEmpty title="审批" detail="暂无审批记录" testID="sprout-profile-approvals-empty" />
      : <div className="flex flex-col items-center gap-1 pt-16 text-center" data-testid="sprout-profile-approvals-empty">
        <Glyph name="approval" size={30} className={cn("mb-1", secondary)} />
        <p className="text-[15px] leading-5 font-medium">审核</p>
        <p className={cn("text-[13px] leading-[18px]", secondary)}>暂无审批记录</p>
      </div>;
  }
  if (mobile) return <section aria-label="审批记录" className="flex min-w-0 flex-col gap-3.5">
    {error && <div className="flex flex-col items-start gap-2"><p role="alert" className={cn("text-[13px] leading-[18px]", secondary)}>{error}</p>
      <Button type="button" variant="glass" size="sm" onClick={() => void refresh()}>重试</Button></div>}
    {!data ? !error && <Loading page /> : <>
      {pending.length > 0 && <>
        <h3 className="text-[17px] leading-[22px] font-semibold">待审批</h3>
        {pending.map((item) => <article key={item.id} className="flex min-w-0 flex-col gap-2.5 rounded-[17px] bg-white p-3.5 dark:bg-[#323232]">
          <p className="flex items-center justify-between text-[12px] leading-4"><span className="font-semibold">{statusLabels[currentStatus(item)] ?? "状态未知"}</span>
            <time dateTime={item.updatedAt} className={secondary}>{clock(item.updatedAt)}</time></p>
          <p className="text-[17px] leading-[22px] font-medium wrap-anywhere">{recordTitle(item)}</p>
          {recordDetail(item) && <p className={cn("text-[15px] leading-5 wrap-anywhere", secondary)}>{recordDetail(item)}</p>}
          {wholeRequest(item) && <p className={cn("text-[13px] leading-[18px] whitespace-pre-wrap wrap-anywhere", item.category === "exec" && "font-mono")}>{item.summary}</p>}
          <p className={cn("text-[13px] leading-[18px] wrap-anywhere", secondary)}>{approvalOrigin(item)}</p>
          <p className={cn("truncate text-[13px] leading-[18px]", secondary)}>{chatSource(item.sessionKind, item.sessionTitle)}</p>
          {noticeOf(item) && <p role="alert" className={cn("text-[13px] leading-[18px]", secondary)}>{noticeOf(item)}</p>}
          {answers(item)}
        </article>)}
      </>}
      {recent.length > 0 && <>
        <h3 className="text-[17px] leading-[22px] font-semibold">审批记录</h3>
        <ul className="flex flex-col gap-[26px] pt-1.5">{recent.map((item) => <li key={item.id}>
          <button type="button" data-testid={`approval-record-${item.id}`} onClick={() => setOpened(item)} className="flex w-full min-w-0 items-start gap-[11px] text-start active:opacity-60">
            <RecordMark item={item} />
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="line-clamp-2 text-[17px] leading-[22px] font-medium wrap-anywhere">{recordTitle(item)}</span>
              {recordDetail(item) && <span className={cn("line-clamp-2 text-[15px] leading-5 wrap-anywhere", secondary)}>{recordDetail(item)}</span>}
              <span className="truncate text-[15px] leading-5 text-[#9a9c9f] dark:text-[#7c7c80]">{outcome(item)} · {day(item.decidedAt ?? item.updatedAt)} · {chatSource(item.sessionKind, item.sessionTitle)}</span>
            </span>
          </button>
        </li>)}</ul>
      </>}
      {recent.length > 0 && <RecordsEnd next={data.nextCursor} reading={readingMore} error={pageError} paged={paged}
        load={(before) => { if (!error) void loadMore(before); }} />}
    </>}
    {opened && <ApprovalRecordSheet item={[...pending, ...recent].find((item) => item.id === opened.id) ?? opened} notice=""
      disabled decide={decide} close={() => setOpened(undefined)} />}
  </section>;
  return <section aria-label="审批记录" className="flex min-w-0 flex-col gap-5">
    {error && <div className="flex flex-wrap items-start gap-2"><Failure message={error} />
      <Button type="button" variant="secondary" size="sm" onClick={() => void refresh()}>重试</Button></div>}
    {!data ? !error && <Loading page /> : <>
      {pending.length > 0 && <div className="flex flex-col gap-1">
        <h3 className="pb-1 text-[16px] leading-[22px] font-medium">需要审核</h3>
        <ul className="flex flex-col gap-px">{pending.map((item) => <DesktopRecord key={item.id} item={item} open notice={noticeOf(item)} answers={answers(item, true)} />)}</ul>
      </div>}
      {recent.length > 0 && <div className="flex flex-col gap-1">
        <h3 className="pb-1 text-[16px] leading-[22px] font-medium">审批记录</h3>
        <ul className="flex flex-col gap-px">{recent.map((item) => <DesktopRecord key={item.id} item={item} open={opened?.id === item.id}
          toggle={() => setOpened((current) => current?.id === item.id ? undefined : item)} />)}</ul>
        <RecordsEnd next={data.nextCursor} reading={readingMore} error={pageError} paged={paged}
          load={(before) => { if (!error) void loadMore(before); }} />
      </div>}
    </>}
  </section>;
}

const secondary = "text-[#676c6c] dark:text-[#adadad]";

/** A request or an unused permission past its deadline counts as expired before the service says so. */
function currentStatus(item: Approval): ApprovalStatus {
  const dispatchExpired = item.status === "approved" && item.dispatchExpiresAt && Date.parse(item.dispatchExpiresAt) <= Date.now();
  return (item.status === "pending" && hasExpired(item)) || dispatchExpired ? "expired" : item.status;
}

function recordTitle(item: Approval) {
  return item.title || (item.category === "websites" ? `访问${siteName(item.origin)}` : item.category === "exec" ? "运行本机命令" : item.summary);
}

/** What the request is for, below the title. */
function recordDetail(item: Approval) {
  return item.explanation || (item.category === "websites" ? item.summary : "");
}

function RecordMark({ item, desktop = false }: { item: Approval; desktop?: boolean }) {
  const Icon = item.category === "websites" ? Globe : item.category === "exec" ? SquareTerminal : item.category === "instance" ? Settings : Wrench;
  return <span aria-hidden="true" className={cn("grid size-8 shrink-0 place-items-center text-[16px] font-medium", desktop ? "rounded-[10px] bg-[#f3f4f5] dark:bg-[#2c2c2e]" : "rounded-[8px] bg-white shadow-[0_1px_4px_#00000014] dark:bg-[#323232]")}>
    {item.category === "apps" ? (item.origin.trim()[0] ?? "S").toUpperCase() : <Icon className="size-[18px]" strokeWidth={1.6} />}</span>;
}

/** The end of the records reads on by itself, like the start of the chat; after a failure it waits for a tap. */
function RecordsEnd({ next, reading, error, paged, load }: { next?: string; reading: boolean; error: string; paged: boolean; load: (before: string) => void }) {
  const end = useRef<HTMLDivElement>(null);
  const read = useRef(load);
  read.current = load;
  useEffect(() => {
    const node = end.current;
    if (!node || !next || error) return;
    const observer = new IntersectionObserver((entries) => { if (entries.some((entry) => entry.isIntersecting)) read.current(next); });
    observer.observe(node);
    return () => observer.disconnect();
  }, [next, error]);
  if (!next && !paged) return null;
  return <div ref={end} data-testid="approval-records-end" className={cn("flex min-h-11 items-center justify-center text-[13px] leading-[18px]", secondary)}>
    {reading ? <span role="status" aria-label="正在加载更早的记录"><Spinner /></span>
      : next ? error ? <button type="button" className="text-[#0264d4] dark:text-[#1493ff]" onClick={() => load(next)}>{error} 重试</button> : null
      : "已到达最早记录"}
  </div>;
}

/** iOS `ApprovalRecordText.outcome`: the answer that was given, not the state it is stored in. */
function outcome(item: Approval) {
  switch (currentStatus(item)) {
    case "pending": return "待审批";
    case "expired": return "已过期";
    case "revoked": return "已撤销";
    case "denied": return item.category === "apps" || wholeRequest(item) ? "已拒绝" : "本次任务内已拒绝";
  }
  switch (item.decision) {
    case "allow_once": return "已允许一次";
    case "allow_for_this_task": return "本次任务内已允许";
    case "allow_all_web_access_for_this_task": return "本次任务内已允许所有网站";
    case "allow_always": return item.category === "websites" ? "始终允许网站" : "始终允许";
    default: return item.status === "approved" ? "已允许" : "已允许一次";
  }
}

function clock(value: string) {
  return new Date(value).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
}

/** “今天09:05”, “昨天14:19”, “11月29日04:12”, with the year only for another year. */
function stamp(value: string) {
  const date = new Date(value);
  const now = new Date();
  const day = (offset: number) => new Date(now.getFullYear(), now.getMonth(), now.getDate() + offset).toDateString();
  if (date.toDateString() === day(0)) return `今天${clock(value)}`;
  if (date.toDateString() === day(-1)) return `昨天${clock(value)}`;
  return `${date.getFullYear() === now.getFullYear() ? "" : `${date.getFullYear()}年`}${date.getMonth() + 1}月${date.getDate()}日${clock(value)}`;
}

/** The list: 今天09:05, 昨天14:19, then only the day (12月9日). */
function day(value: string) {
  const text = stamp(value);
  return /^[今昨]天/.test(text) ? text : text.replace(/\d{1,2}:\d{2}$/, "").trim();
}

function DecisionButtons({ item, disabled, decide, desktop = false }: { item: Approval; desktop?: boolean; disabled: boolean; decide: (item: Approval, decision: ApprovalDecision) => void }) {
  const options = currentStatus(item) === "pending" ? offeredDecisions(item) : [];
  const primary = options.find((option) => option.id !== "deny")?.id;
  if (!options.length) return null;
  return <div className="flex flex-col gap-2.5">{options.map((option) => <button key={option.id} type="button" disabled={disabled} onClick={() => decide(item, option.id)}
    className={cn("min-h-9 rounded-full px-4 font-medium transition-opacity", desktop ? "text-[14px] hover:opacity-90" : "text-[17px]", "active:opacity-80 disabled:opacity-50", option.id === primary
      ? "bg-linear-to-r from-[#0063d3] to-[#4253e3] text-white" : "bg-black/7 dark:bg-white/12")}>{option.title}</button>)}</div>;
}

const tints: Record<ApprovalStatus, { tag: string; dot: string }> = {
  pending: { tag: "bg-[#ff9500]/13", dot: "bg-[#ff9500]" },
  approved: { tag: "bg-[#34c759]/13", dot: "bg-[#34c759]" },
  consumed: { tag: "bg-[#34c759]/13", dot: "bg-[#34c759]" },
  denied: { tag: "bg-[#ff3b30]/13", dot: "bg-[#ff3b30]" },
  revoked: { tag: "bg-[#ff3b30]/13", dot: "bg-[#ff3b30]" },
  expired: { tag: "bg-[#8e8e93]/13", dot: "bg-[#8e8e93]" },
};

/** iOS `ApprovalRecordSheet`: what was answered, what was asked and when; a request still waiting is answered here. */
function ApprovalRecordSheet({ item, error, retry, missing = false, notice, disabled, decide, close }: {
  item?: Approval; error?: string; retry?: () => void; missing?: boolean; notice: string; disabled: boolean;
  decide: (item: Approval, decision: ApprovalDecision) => void; close: () => void;
}) {
  const tint = item && (tints[currentStatus(item)] ?? tints.expired);
  return <BottomSheet title={item ? recordTitle(item) : "审批申请"} description="审批详情" close={close} data-testid="approval-record-sheet">
    <div className="flex min-w-0 flex-col">
      {item && tint ? <>
        <span className={cn("flex h-[27px] items-center gap-[7px] self-start rounded-[6px] px-2.5 text-[15px] text-[#101010]/75 dark:text-[#f4f4f4]/75", tint.tag)}>
          <span aria-hidden="true" className={cn("size-2 rounded-full", tint.dot)} />{outcome(item)}</span>
        <h2 className="mt-[21px] text-[18px] leading-6 font-semibold whitespace-pre-wrap wrap-anywhere">{recordTitle(item)}</h2>
        {recordDetail(item) && <p className="mt-2.5 wrap-anywhere">{recordDetail(item)}</p>}
        <time dateTime={item.decidedAt ?? item.updatedAt} className={cn("mt-1 text-[13px] leading-[18px]", secondary)}>{stamp(item.decidedAt ?? item.updatedAt)} · {chatSource(item.sessionKind, item.sessionTitle)}</time>
        {wholeRequest(item) && <>
          <h3 className="mt-[22px] text-[13px] leading-[18px] font-semibold">{item.category === "exec" ? "命令" : "详情"}</h3>
          <p className={cn("mt-2 rounded-[14px] bg-black/[0.04] p-3 text-[13px] leading-[18px] whitespace-pre-wrap wrap-anywhere select-text dark:bg-white/8", item.category === "exec" && "font-mono", secondary)}>{item.summary}</p>
          {item.category === "exec" && currentStatus(item) === "pending" && <p className={cn("mt-2 text-[13px] leading-[18px]", secondary)}>{commandScope}</p>}
        </>}
        {item.category === "apps" && item.origin && <>
          <h3 className="mt-[26px] text-[13px] leading-[18px] font-semibold">详细信息</h3>
          <p className="mt-3 grid grid-cols-[auto_minmax(0,1fr)] gap-1 text-[13px] leading-[18px]"><span className="font-medium">{term.app}</span><span className="wrap-anywhere">{item.origin}</span></p>
        </>}
        {currentStatus(item) === "pending" && <div className="mt-5"><DecisionButtons item={item} disabled={disabled} decide={decide} /></div>}
        {notice && <p role="alert" className={cn("mt-2 text-[13px] leading-[18px]", secondary)}>{notice}</p>}
      </> : missing ? <p className={secondary}>当前审批记录不可用。</p> : !error && <Loading page />}
      {error && <div className="mt-3 flex flex-col items-start gap-2"><p role="alert" className={cn("text-[13px] leading-[18px]", secondary)}>{error}</p>
        {retry && <Button type="button" variant="glass" size="sm" onClick={retry}>重试</Button>}</div>}
    </div>
  </BottomSheet>;
}

/**
 * A row of the desktop's list: the kind's tile, title, reason, and the answer with its time. It opens in place,
 * one at a time, to show the whole request; one that still waits is always open, with its answers.
 */
function DesktopRecord({ item, open, toggle, notice, answers }: {
  item: Approval; open: boolean; toggle?: () => void; notice?: string; answers?: ReactNode;
}) {
  const waiting = currentStatus(item) === "pending";
  const at = item.decidedAt ?? item.updatedAt;
  const detail = recordDetail(item);
  const line = <>
    <RecordMark item={item} desktop />
    <span className="flex min-w-0 flex-1 flex-col">
      <span className={cn("text-[14px] leading-5 font-medium wrap-anywhere", !open && "line-clamp-2")}>{recordTitle(item)}</span>
      {detail && <span className={cn("text-[14px] leading-5 wrap-anywhere", !open && "line-clamp-2", secondary)}>{detail}</span>}
      <span className={cn("mt-0.5 text-[12px] leading-[18px]", secondary)}>{outcome(item)} · <time dateTime={at}>{open ? stamp(at) : day(at)}</time> · {chatSource(item.sessionKind, item.sessionTitle)}</span>
    </span>
  </>;
  const row = "-mx-2 flex w-[calc(100%+16px)] min-w-0 items-start gap-3 rounded-[10px] p-2 text-start";
  return <li data-testid={`approval-record-${item.id}`}>
    {toggle ? <button type="button" aria-expanded={open} onClick={toggle} className={cn(row, "outline-none hover:bg-[#f3f4f5] focus-visible:ring-2 focus-visible:ring-sky-700 dark:hover:bg-[#2c2c2e]")}>
      {line}<Glyph name="chevron.down" size={16} className={cn("mt-0.5 motion-safe:transition-transform motion-safe:duration-150", secondary, open && "rotate-180")} />
    </button> : <div className={row}>{line}</div>}
    {open && <div className="flex min-w-0 flex-col gap-2.5 ps-11 pt-1 pb-3">
      <div className={cn("max-h-[150px] overflow-y-auto overscroll-contain rounded-[12px] bg-[#f3f4f5] p-3 text-[13px] leading-[18px] dark:bg-white/[0.06]", secondary)}>
        <p className="font-medium text-[#111112] dark:text-[#f4f4f4]">{approvalOrigin(item)}</p>
        {item.summary && item.summary !== recordTitle(item) && item.summary !== detail && <p className={cn("mt-1 whitespace-pre-wrap wrap-anywhere select-text", item.category === "exec" && "font-mono text-[12px]")}>{item.summary}</p>}
        {item.category === "exec" && waiting && <p className="mt-1.5">{commandScope}</p>}
      </div>
      {notice && <p role="alert" className="text-[13px] leading-[18px] text-[#c02038] dark:text-[#ff5a66]">{notice}</p>}
      {answers}
    </div>}
  </li>;
}
