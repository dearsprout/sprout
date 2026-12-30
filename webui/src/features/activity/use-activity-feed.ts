import { useCallback, useEffect, useRef, useState } from "react";
import { isConnectionFailure, streamPanel } from "@/client/api";
import { errorMessage } from "@/client/format";
import type { PanelEvent } from "@/client/api";
import { activityAPI, applyUpdate, recordFromUpdate } from "./activity-api";
import type { ActivityRecord, ActivityUpdate } from "./activity-api";

/** What an open detail learns about its thread: a merged frame, or that it must read again. */
export type ThreadSignal = { kind: "merge"; update: ActivityUpdate } | { kind: "refresh" };

interface FeedState {
  activities?: ActivityRecord[];
  nextCursor?: string;
  error: string;
  loadingMore: boolean;
  moreError: string;
}

const emptyState: FeedState = { error: "", loadingMore: false, moreError: "" };

// What was read last, so the panel shows it at once when it opens again or the chat changes.
let kept: Pick<FeedState, "activities" | "nextCursor"> = {};

function sortRecords(records: ActivityRecord[]) {
  return records.sort((a, b) => b.createdAt.localeCompare(a.createdAt) || b.id.localeCompare(a.id));
}

/**
 * The activity threads of every chat: a list snapshot, then the panel's stream from its seq. A frame merges only onto the thread version it was built on (its base sequence); anything else re-reads that thread.
 */
export function useActivityFeed({ enabled, paused, reportFailure }: {
  enabled: boolean;
  paused: boolean;
  reportFailure?: () => void;
}) {
  const [state, setState] = useState<FeedState>(() => ({ ...emptyState, ...kept }));
  const [reload, setReload] = useState(0);
  const records = useRef(new Map((kept.activities ?? []).map((record) => [record.id, record])));
  const listeners = useRef(new Map<string, Set<(signal: ThreadSignal) => void>>());
  const scope = useRef<{ controller: AbortController; applied: number; refreshing: Set<string>; deletedChats: Set<string> }>(undefined);

  const notify = useCallback((id: string, signal: ThreadSignal) => {
    listeners.current.get(id)?.forEach((listener) => listener(signal));
  }, []);

  const publish = useCallback(() => {
    setState((previous) => ({ ...previous, activities: sortRecords([...records.current.values()]) }));
  }, []);

  useEffect(() => { kept = { activities: state.activities, nextCursor: state.nextCursor }; }, [state.activities, state.nextCursor]);

  useEffect(() => {
    if (!enabled || paused) return;
    const controller = new AbortController();
    const current = { controller, applied: 0, refreshing: new Set<string>(), deletedChats: new Set<string>() };
    scope.current = current;
    let close: (() => void) | undefined;
    let retry: number | undefined;
    let attempts = 0;
    const live = () => scope.current === current && !controller.signal.aborted;

    async function refreshThread(id: string) {
      if (current.refreshing.has(id)) return;
      current.refreshing.add(id);
      try {
        const record = await activityAPI.record(id, controller.signal);
        if (!live() || current.deletedChats.has(record.sessionId)) return;
        records.current.set(record.id, record);
        publish();
        notify(id, { kind: "refresh" });
      } catch (failure) {
        if (!live()) return;
        if (isConnectionFailure(failure)) reportFailure?.();
      } finally {
        current.refreshing.delete(id);
      }
    }

    function receive(event: PanelEvent) {
      if (!live() || event.seq <= current.applied) return;
      current.applied = event.seq;
      if (event.kind === "activity.updated") merge(event as unknown as ActivityUpdate);
      else if (event.kind === "session.renamed") {
        for (const record of records.current.values()) if (record.sessionId === event.sessionId) {
          records.current.set(record.id, { ...record, sessionTitle: event.sessionTitle ?? record.sessionTitle, sessionKind: event.sessionKind ?? record.sessionKind });
        }
        publish();
      } else if (event.kind === "session.deleted") {
        // A read that began before must not bring its threads back.
        current.deletedChats.add(event.sessionId);
        for (const record of [...records.current.values()]) if (record.sessionId === event.sessionId) records.current.delete(record.id);
        publish();
      }
    }

    function merge(update: ActivityUpdate) {
      const known = records.current.get(update.activityId);
      if (known && !update.code && known.details.actionsBaseSeq === update.actionsBaseSeq) {
        records.current.set(known.id, applyUpdate(known, update));
        publish();
        notify(known.id, { kind: "merge", update });
      } else if (!known && update.actionsBaseSeq === 0 && !update.code) {
        records.current.set(update.activityId, recordFromUpdate(update));
        publish();
      } else {
        void refreshThread(update.activityId);
      }
    }

    async function start() {
      try {
        const list = await activityAPI.list(undefined, controller.signal);
        if (!live()) return;
        records.current = new Map(list.activities.map((record) => [record.id, record]));
        current.applied = list.seq;
        setState({ ...emptyState, activities: sortRecords([...list.activities]), nextCursor: list.nextCursor });
        for (const id of listeners.current.keys()) notify(id, { kind: "refresh" });
        close = streamPanel(list.seq, receive, (connection) => {
          if (!live()) return;
          if (connection === "open") attempts = 0;
          if (connection === "closed") {
            // The service refused to resume this cursor: read a new snapshot and subscribe from its seq.
            close?.();
            close = undefined;
            if (attempts++ < 3) retry = window.setTimeout(() => { if (live()) void start(); }, 500 * attempts);
            else setState((previous) => ({ ...previous, error: "活动更新已中断，请重试。" }));
          }
        });
      } catch (failure) {
        if (!live()) return;
        if (isConnectionFailure(failure)) reportFailure?.();
        setState((previous) => ({ ...previous, error: errorMessage(failure) }));
      }
    }
    void start();
    return () => {
      controller.abort();
      close?.();
      window.clearTimeout(retry);
      if (scope.current === current) scope.current = undefined;
    };
  }, [enabled, paused, reload, notify, publish, reportFailure]);

  const loadMore = useCallback(async () => {
    const current = scope.current;
    if (!current || state.loadingMore || !state.nextCursor) return;
    const cursor = state.nextCursor;
    setState((previous) => ({ ...previous, loadingMore: true, moreError: "" }));
    try {
      const page = await activityAPI.list(cursor, current.controller.signal);
      if (scope.current !== current) return;
      for (const record of page.activities) if (!records.current.has(record.id) && !current.deletedChats.has(record.sessionId)) records.current.set(record.id, record);
      setState((previous) => ({
        ...previous, loadingMore: false, nextCursor: page.nextCursor,
        activities: sortRecords([...records.current.values()]),
      }));
    } catch (failure) {
      if (scope.current !== current) return;
      setState((previous) => ({ ...previous, loadingMore: false, moreError: errorMessage(failure) }));
    }
  }, [state.loadingMore, state.nextCursor]);

  /** Replaces a thread with a record the caller just read or changed (for example after stopping it). */
  const accept = useCallback((record: ActivityRecord) => {
    records.current.set(record.id, record);
    publish();
  }, [publish]);

  const observe = useCallback((id: string, listener: (signal: ThreadSignal) => void) => {
    const set = listeners.current.get(id) ?? new Set();
    set.add(listener);
    listeners.current.set(id, set);
    return () => {
      set.delete(listener);
      if (!set.size) listeners.current.delete(id);
    };
  }, []);

  return {
    activities: state.activities,
    error: state.error,
    hasMore: Boolean(state.nextCursor),
    loadingMore: state.loadingMore,
    moreError: state.moreError,
    loadMore,
    retry: () => setReload((value) => value + 1),
    accept,
    observe,
    record: (id: string) => records.current.get(id),
  };
}

export type ActivityFeed = ReturnType<typeof useActivityFeed>;
