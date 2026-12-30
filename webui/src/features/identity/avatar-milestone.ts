import { useEffect, useSyncExternalStore } from "react";
import { api, streamGoalUpdates } from "@/client/api";
import type { OwnerGoalSnapshot } from "@/client/api";
import { hasMultiplexedStreams } from "@/client/live-transport";

/** Each completed goal plays the avatar milestone video once. Portraits compare against the sequence they last played. */
let sequence = 0;
let lastAt = 0;
const listeners = new Set<() => void>();

export function celebrateMilestone() {
  const now = Date.now();
  // A goal completed here also arrives through the goal stream; one celebration covers both.
  if (now - lastAt < 10_000) return;
  lastAt = now;
  sequence++;
  listeners.forEach((listener) => listener());
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export function useMilestoneSequence() {
  return useSyncExternalStore(subscribe, () => sequence, () => 0);
}

function completedKeys(snapshot: OwnerGoalSnapshot) {
  return new Map(snapshot.goals.map((goal) => [`${goal.sessionId}\n${goal.id}`, goal.status]));
}

/**
 * Watches goals the assistant completes in any session. Without multiplexed streams a further
 * EventSource would compete with the chat streams, so only goals completed in this window count there.
 */
export function useGoalMilestones(paused = false) {
  useEffect(() => {
    if (paused || !hasMultiplexedStreams()) return;
    const controller = new AbortController();
    let known: Map<string, string> | undefined;
    let close: (() => void) | undefined;
    let reading: Promise<number | undefined> | undefined;

    function read() {
      reading ??= api.ownerGoalSnapshot(controller.signal).then((snapshot) => {
        const next = completedKeys(snapshot);
        if (known && [...next].some(([key, status]) => status === "completed" && known!.has(key) && known!.get(key) !== "completed")) {
          celebrateMilestone();
        }
        known = next;
        return snapshot.revision;
      }, () => undefined).finally(() => { reading = undefined; });
      return reading;
    }

    void read().then((revision) => {
      if (controller.signal.aborted || revision === undefined) return;
      close = streamGoalUpdates(revision, (update) => {
        if (update.change === "updated") void read();
      }, () => void read());
    });
    return () => {
      controller.abort();
      close?.();
    };
  }, [paused]);
}
