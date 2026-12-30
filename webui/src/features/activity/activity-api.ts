import { APIError, request } from "@/client/api";

/** ACT-01 activity feed (docs/tech/api/http-sse.md). */
export interface ActivityThread {
  id: string;
  name: string;
  subtitle?: string;
  statusTitle?: string;
  icon?: string;
  status: string;
  finishStatus?: "success" | "failed" | "cancelled" | (string & {});
  finishStatusReason?: string;
  finishMessage?: string;
  createdAt: string;
  finishedAt?: string;
}

/** What an executor is doing right now. A new step brings a frame; the time it takes is counted here. */
export interface ActivityCurrent {
  kind: string;
  label: string;
  tool?: string;
  phase?: string;
  startedAt: string;
  lastActivityAt: string;
}

export interface ActivitySection {
  sectionKey: string;
  sectionTitle: string;
  sectionOrder: number;
  status: string;
  current?: ActivityCurrent;
}

export interface ActivityAction {
  id: string;
  actionIndex: number;
  actionSeq: number;
  agentId?: string;
  icon?: string;
  title: string;
  subtitle?: string;
  status: "running" | "success" | "failed" | (string & {});
  createdAt: string;
  sectionKey: string;
  sectionTitle: string;
  sectionOrder: number;
}

export interface ActivityRecord {
  /** The chat the work belongs to. */
  sessionId: string;
  sessionTitle: string;
  sessionKind: string;
  id: string;
  type: string;
  createdAt: string;
  title: string;
  subtitle?: string;
  statusTitle?: string;
  status: string;
  details: {
    thread: ActivityThread;
    sections: ActivitySection[];
    actions: ActivityAction[];
    actionsLazy?: boolean;
    actionCount: number;
    actionsBaseSeq: number;
  };
}

export interface ActivityList {
  seq: number;
  activities: ActivityRecord[];
  nextCursor?: string;
}

export interface ActivityActionPage {
  actions: ActivityAction[];
  actionCount: number;
  nextCursor?: string;
  actionsBaseSeq: number;
}

export interface ActivityReport {
  action: ActivityAction;
  report: string;
  nextCursor?: string;
  actionsBaseSeq: number;
}

export interface ActivityUpdate {
  seq: number;
  sessionId: string;
  sessionTitle: string;
  sessionKind: string;
  activityId: string;
  thread: ActivityThread;
  sections: ActivitySection[];
  actionCount: number;
  actionsUpdate: ActivityAction[];
  actionsRemoved: string[];
  actionsBaseSeq: number;
  /** `activity_refresh_required`: this frame cannot be merged. */
  code?: string;
}

function query(values: Record<string, string | number | undefined>) {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(values)) if (value !== undefined && value !== "") params.set(key, String(value));
  return params.toString();
}

function read<T>(path: string, init?: RequestInit) {
  return request<T>(path, { cache: "no-store", ...init });
}

export const activityAPI = {
  list: (cursor?: string, signal?: AbortSignal) =>
    read<ActivityList>(`/activity?${query({ limit: 30, cursor })}`, { signal }),
  record: (id: string, signal?: AbortSignal) =>
    read<ActivityRecord>(`/activity/${encodeURIComponent(id)}`, { signal }),
  actions: (activityID: string, options: { cursor?: string; baseSeq?: number }, signal?: AbortSignal) =>
    read<ActivityActionPage>(`/activity/${encodeURIComponent(activityID)}/actions?${query({
      limit: 50, cursor: options.cursor, baseSeq: options.baseSeq,
    })}`, { signal }),
  report: (activityID: string, actionID: string, options: { cursor?: string; baseSeq?: number }, signal?: AbortSignal) =>
    read<ActivityReport>(`/activity/${encodeURIComponent(activityID)}/actions/${encodeURIComponent(actionID)}?${query({
      cursor: options.cursor, baseSeq: options.baseSeq,
    })}`, { signal }),
  stop: (id: string, signal?: AbortSignal) =>
    read<ActivityRecord>(`/activity/${encodeURIComponent(id)}/status`, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ status: "stop" }), signal,
    }),
};

export function refreshRequired(failure: unknown) {
  return failure instanceof APIError && failure.code === "activity_refresh_required";
}

/** Merges actions by id and keeps the thread order (actionIndex ascending). */
export function mergeActions(current: ActivityAction[], incoming: ActivityAction[], removed: string[] = []) {
  const byID = new Map(current.map((action) => [action.id, action]));
  for (const id of removed) byID.delete(id);
  for (const action of incoming) byID.set(action.id, { ...byID.get(action.id), ...action });
  return [...byID.values()].sort((a, b) => a.actionIndex - b.actionIndex);
}

/** A record for a thread first seen on the stream (base sequence 0). */
export function recordFromUpdate(update: ActivityUpdate): ActivityRecord {
  return {
    sessionId: update.sessionId,
    sessionTitle: update.sessionTitle,
    sessionKind: update.sessionKind,
    id: update.activityId,
    type: "activity_thread",
    createdAt: update.thread.createdAt,
    title: update.thread.name,
    subtitle: update.thread.subtitle,
    statusTitle: update.thread.statusTitle,
    status: update.thread.status,
    details: {
      thread: update.thread,
      sections: update.sections,
      actions: mergeActions([], update.actionsUpdate).slice(-10),
      actionsLazy: true,
      actionCount: update.actionCount,
      actionsBaseSeq: update.seq,
    },
  };
}

/** Applies a frame whose base sequence matches the record's version. */
export function applyUpdate(record: ActivityRecord, update: ActivityUpdate): ActivityRecord {
  const actions = mergeActions(record.details.actions, update.actionsUpdate, update.actionsRemoved).slice(-10);
  return {
    ...record,
    sessionTitle: update.sessionTitle,
    sessionKind: update.sessionKind,
    title: update.thread.name,
    subtitle: update.thread.subtitle,
    statusTitle: update.thread.statusTitle,
    status: update.thread.status,
    details: {
      ...record.details,
      thread: update.thread,
      sections: update.sections,
      actions: actions,
      actionCount: update.actionCount,
      actionsBaseSeq: update.seq,
    },
  };
}

/** What each executor is doing beyond its listed steps: a running step already shows its tool, and a parent only waits for its subtasks. */
export function currentSteps(sections: ActivitySection[], actions: Pick<ActivityAction, "sectionKey" | "status">[]) {
  const busy = sections.filter((section) => section.current);
  return new Map(busy.filter(({ sectionKey, current }) => {
    if (current?.kind === "waiting_subtasks") return busy.length === 1;
    return current?.kind !== "tool" || !actions.some((action) => action.sectionKey === sectionKey && action.status === "running");
  }).map((section) => [section.sectionKey, section.current!]));
}

/** 12 秒, 3 分 20 秒, 1 小时 5 分. */
export function elapsedText(milliseconds: number) {
  const seconds = Math.max(0, Math.floor(milliseconds / 1000)), minutes = Math.floor(seconds / 60);
  if (minutes >= 60) return `${Math.floor(minutes / 60)} 小时 ${minutes % 60} 分`;
  return minutes > 0 ? `${minutes} 分 ${seconds % 60} 秒` : `${seconds} 秒`;
}

export function isRunning(record: Pick<ActivityRecord, "status"> | ActivityThread) {
  return record.status === "running" || record.status === "queued";
}
