import { useCallback, useEffect, useRef, useState } from "react";
import { api, streamIdentity } from "@/client/api";
import type { Identity } from "@/client/api";
import { hasMultiplexedStreams, notifySharedChange, refreshSharedState } from "@/client/live-transport";

export const defaultIdentity: Identity = { name: "Sprout", avatar: { revision: 0, updatedAtMs: 0 } };
export type UpdateIdentity = (next: Identity, source?: "avatar") => void;

export function useIdentity(paused = false) {
  const [identity, setIdentity] = useState(defaultIdentity);
  const change = useRef(0);
  const apply = useCallback<UpdateIdentity>((next, source) => {
    change.current++;
    setIdentity((previous) => {
      const avatar = next.avatar.revision < previous.avatar.revision ? previous.avatar : next.avatar;
      return { ...(source === "avatar" ? previous : next), avatar };
    });
  }, []);
  const update = useCallback<UpdateIdentity>((next, source) => {
    apply(next, source);
    if (!hasMultiplexedStreams()) notifySharedChange("identity");
  }, [apply]);

  useEffect(() => {
    if (paused) return;
    const controller = new AbortController();
    let disconnect: (() => void) | undefined;
    let reading = false;

    async function read() {
      if (reading || controller.signal.aborted) return;
      reading = true;
      const version = change.current;
      try {
        const next = await api.identity(controller.signal);
        if (!controller.signal.aborted && change.current === version && next?.avatar) apply(next);
      } finally {
        reading = false;
      }
    }

    const refresh = () => { void read().catch(() => undefined); };
    refresh();
    if (hasMultiplexedStreams()) disconnect = streamIdentity(apply, refresh);
    else disconnect = refreshSharedState("identity", refresh);
    return () => {
      controller.abort();
      disconnect?.();
    };
  }, [apply, paused]);

  return { identity, update };
}
