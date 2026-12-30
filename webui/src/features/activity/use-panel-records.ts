import { useCallback, useEffect, useRef, useState } from "react";
import { streamPanel } from "@/client/api";
import type { PanelEvent } from "@/client/api";
import { errorMessage } from "@/client/format";

// The last read of each list, so the panel shows it at once when it opens again or the chat changes.
const kept = new Map<string, unknown>();

/**
 * One panel list of every chat (approvals, browser windows): a snapshot that is read again when the stream names a
 * change. `read` gets what is on screen, to cover the pages already loaded.
 */
export function usePanelRecords<T extends { seq: number }>(name: string, kinds: readonly PanelEvent["kind"][],
  read: (signal: AbortSignal, shown?: T) => Promise<T>) {
  const [data, setData] = useState(() => kept.get(name) as T | undefined);
  const [error, setError] = useState("");
  const latest = useRef(data);
  const controller = useRef<AbortController>(undefined);
  const running = useRef<Promise<void>>(undefined);
  const again = useRef(false);

  const show = useCallback((next: T) => {
    latest.current = next;
    kept.set(name, next);
    setData(next);
  }, [name]);

  /** A change during a read makes it read once more, so a busy stream never keeps a read from finishing. */
  const refresh = useCallback(() => {
    again.current = true;
    if (running.current) return running.current;
    const signal = controller.current?.signal;
    if (!signal || signal.aborted) return Promise.resolve();
    const work: Promise<void> = Promise.resolve().then(async () => {
      try {
        while (again.current) {
          again.current = false;
          const next = await read(signal, latest.current);
          if (signal.aborted) return;
          show(next);
          setError("");
        }
      } catch (failure) {
        if (!signal.aborted) setError(errorMessage(failure));
      } finally {
        if (running.current === work) running.current = undefined;
      }
    });
    running.current = work;
    return work;
  }, [read, show]);

  useEffect(() => {
    const current = new AbortController();
    controller.current = current;
    let close: (() => void) | undefined;
    let soon: number | undefined;
    let retry: number | undefined;
    const readSoon = () => { soon ??= window.setTimeout(() => { soon = undefined; void refresh(); }, 150); };
    const restart = () => { retry = window.setTimeout(() => void start(), 3000); };
    async function start() {
      await refresh();
      if (current.signal.aborted) return;
      if (!latest.current) { restart(); return; }
      close = streamPanel(latest.current.seq, (event) => {
        if (kinds.includes(event.kind) && event.seq > (latest.current?.seq ?? 0)) readSoon();
      }, (state) => {
        if (state !== "closed") return;
        close?.();
        restart();
      });
    }
    void start();
    window.addEventListener("online", readSoon);
    return () => {
      current.abort();
      running.current = undefined;
      close?.();
      window.clearTimeout(soon);
      window.clearTimeout(retry);
      window.removeEventListener("online", readSoon);
    };
  }, [kinds, refresh]);

  return { data, error, refresh, show, latest };
}
