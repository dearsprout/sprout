import { useEffect, useRef, useState } from "react";
import type { ConnectorConnectInfo } from "@/client/api";

export function useConnectorOAuth(refresh: () => void, setFailure: (message: string | undefined) => void) {
  const pending = useRef<{ controller: AbortController; tab: Window } | undefined>(undefined);
  const awaitingReturn = useRef(false);
  const [opening, setOpening] = useState<string>();

  useEffect(() => {
    function onFocus() {
      if (awaitingReturn.current) {
        awaitingReturn.current = false;
        refresh();
      }
    }
    window.addEventListener("focus", onFocus);
    return () => {
      window.removeEventListener("focus", onFocus);
      pending.current?.controller.abort();
      pending.current?.tab.close();
      pending.current = undefined;
    };
  }, [refresh]);

  async function open(action: string, load: (signal: AbortSignal) => Promise<ConnectorConnectInfo | null>) {
    if (pending.current) return;
    setFailure(undefined);
    // Reserve a tab during the click so the browser permits the later navigation.
    const tab = window.open("about:blank", "_blank");
    if (!tab) {
      setFailure("浏览器拦截了授权页面。允许弹出窗口后重试。");
      return;
    }
    tab.opener = null;
    const controller = new AbortController();
    pending.current = { controller, tab };
    setOpening(action);
    try {
      const info = await load(controller.signal);
      if (controller.signal.aborted || tab.closed || info === null) return;
      const link = info?.action?.url;
      if (info?.action?.type !== "oauth" || typeof link !== "string" ||
        !/^https:\/\/[^/@\\?#]+(?:[/?#]|$)/i.test(link) || /[\x00-\x20\x7f\\]/.test(link)) {
        throw new Error("unsupported connector authorization");
      }
      const target = new URL(link);
      if (target.protocol !== "https:" || !target.hostname || target.username || target.password) {
        throw new Error("invalid connector authorization URL");
      }
      tab.location.replace(target.href);
      pending.current = undefined;
      awaitingReturn.current = true;
    } catch {
      if (!controller.signal.aborted) setFailure("无法打开授权页面。请重试。");
    } finally {
      if (pending.current?.controller === controller) {
        pending.current = undefined;
        tab.close();
      }
      if (!controller.signal.aborted) setOpening(undefined);
    }
  }

  function cancel() {
    pending.current?.controller.abort();
    pending.current?.tab.close();
    pending.current = undefined;
    setOpening(undefined);
  }

  return { open, opening, cancel };
}
