import { useEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { Goal, OwnedGoal } from "@/client/api";
import { errorMessage } from "@/client/format";
import { celebrateMilestone } from "@/features/identity/avatar-milestone";
import { term } from "../../lib/skin-theme.ts";

type ToggleStatus = "active" | "completed";

export type GoalPlacement =
  | { type: "active"; index: number }
  | { type: "completed"; visit: number; date?: number }
  | { type: "detail" };

type PendingGoal = { status: ToggleStatus; placement: GoalPlacement; queued?: boolean; reversing?: boolean };
type FailedGoal = { text: string; competingRevision?: number };
type RetainedGoal = { index: number; revision: number };
type RetainedCompletion = Extract<GoalPlacement, { type: "completed" }>;

export function goalKey(sessionID: string, goalID: string) {
  return JSON.stringify([sessionID, goalID]);
}

function keyFor(goal: OwnedGoal) {
  return goalKey(goal.sessionId, goal.id);
}

function toggledStatus(status: Goal["status"]): ToggleStatus {
  return status === "completed" ? "active" : "completed";
}

export function goalDate(goal: Goal) {
  for (const date of [goal.lastEventAt, goal.createdAt]) {
    if (!date) continue;
    const time = Date.parse(date);
    if (Number.isFinite(time)) return time;
  }
}

const monthLabel = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long" });

export function completedGoalMonths(items: { goal: OwnedGoal; date?: number }[]) {
  const months = new Map<string, { key: string; label: string; latest: number; items: typeof items }>();
  for (const item of items) {
    const date = item.date === undefined ? undefined : new Date(item.date);
    const key = date ? `${date.getFullYear()}-${date.getMonth() + 1}` : "undated";
    const latest = item.date ?? -Infinity;
    const month = months.get(key);
    if (month) {
      month.items.push(item);
      month.latest = Math.max(month.latest, latest);
    } else {
      months.set(key, { key, label: date ? monthLabel.format(date) : "—", latest, items: [item] });
    }
  }
  return [...months.values()].sort((a, b) => b.latest - a.latest).map((month) => ({
    ...month,
    items: month.items.sort((a, b) => (b.date ?? -Infinity) - (a.date ?? -Infinity)),
  }));
}

export function useGoalCompletion(completedVisit: number) {
  const inFlight = useRef(new Map<string, PendingGoal>());
  const [pending, setPending] = useState(new Map<string, PendingGoal>());
  const [confirmed, setConfirmed] = useState(new Map<string, OwnedGoal>());
  const [errors, setErrors] = useState(new Map<string, FailedGoal>());
  const [retainedActive, setRetainedActive] = useState(new Map<string, RetainedGoal>());
  const [retainedCompleted, setRetainedCompleted] = useState(new Map<string, RetainedCompletion>());
  const [readVersion, setReadVersion] = useState(0);

  useEffect(() => {
    setRetainedCompleted((current) => {
      const next = new Map([...current].filter(([, placement]) => placement.visit === completedVisit));
      return next.size === current.size ? current : next;
    });
  }, [completedVisit]);

  function acknowledge(goals: OwnedGoal[]) {
    const revisions = new Map(goals.map((goal) => [keyFor(goal), goal]));
    setConfirmed((current) => {
      if (!current.size) return current;
      const next = new Map(current);
      for (const [key, goal] of current) {
        if ((revisions.get(key)?.revision ?? -1) >= goal.revision) next.delete(key);
      }
      return next.size === current.size ? current : next;
    });
    setRetainedActive((current) => {
      if (!current.size) return current;
      const next = new Map(current);
      for (const [key, hold] of current) {
        const goal = revisions.get(key);
        if (goal && goal.revision >= hold.revision && goal.status !== "completed") next.delete(key);
      }
      return next.size === current.size ? current : next;
    });
  }

  function confirm(goal: OwnedGoal, placement: GoalPlacement) {
    const key = keyFor(goal);
    if (goal.status === "completed") celebrateMilestone();
    setConfirmed((current) => (current.get(key)?.revision ?? -1) > goal.revision ? current : new Map(current).set(key, goal));
    if (placement.type === "active") {
      setRetainedActive((current) => {
        if (goal.status === "completed") return new Map(current).set(key, { index: placement.index, revision: goal.revision });
        if (!current.has(key)) return current;
        const next = new Map(current);
        next.delete(key);
        return next;
      });
    } else if (placement.type === "completed") {
      setRetainedCompleted((current) => {
        if ((current.get(key)?.visit ?? -1) > placement.visit) return current;
        return new Map(current).set(key, placement);
      });
    }
  }

  function publish(key: string, action?: PendingGoal) {
    if (action) inFlight.current.set(key, action);
    else inFlight.current.delete(key);
    setPending(new Map(inFlight.current));
  }

  async function change(goal: OwnedGoal, placement: GoalPlacement) {
    const key = keyFor(goal);
    const running = inFlight.current.get(key);
    if (running) {
      if (!running.reversing) publish(key, { ...running, queued: !running.queued });
      return;
    }
    const lastFailure = errors.get(key)?.competingRevision;
    if (lastFailure !== undefined && goal.revision <= lastFailure) return;
    setErrors((current) => {
      if (!current.has(key)) return current;
      const next = new Map(current);
      next.delete(key);
      return next;
    });
    const status = toggledStatus(goal.status);
    let revision = goal.revision;
    publish(key, { status, placement });
    try {
      const first = await api.updateGoal(goal.sessionId, goal.id, { revision, status });
      confirm({ ...first, sessionId: goal.sessionId }, placement);
      if (inFlight.current.get(key)?.queued) {
        const reverse = toggledStatus(first.status);
        revision = first.revision;
        publish(key, { status: reverse, placement, reversing: true });
        const second = await api.updateGoal(goal.sessionId, goal.id, { revision, status: reverse });
        confirm({ ...second, sessionId: goal.sessionId }, placement);
      }
    } catch (failure) {
      const competing = failure instanceof APIError && failure.status === 409;
      setErrors((current) => new Map(current).set(key, {
        text: competing ? `${term.goal}已被更新，请重新确认后操作。` : errorMessage(failure),
        competingRevision: competing ? revision : undefined,
      }));
    } finally {
      publish(key);
      setReadVersion((current) => current + 1);
    }
  }

  return { pending, confirmed, errors, retainedActive, retainedCompleted, readVersion, change, confirm, acknowledge };
}
