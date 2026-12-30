import { useCallback, useEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { Session, AppPublication } from "@/client/api";
import { readDynamicApp } from "@/features/apps/dynamic-app-api";
import type { DynamicPublication } from "@/features/apps/dynamic-app-api";
import { knownAppKind, rememberAppKind } from "@/features/apps/app-menu";
import { term } from "@/lib/skin-theme";

type AppOpenStage = "inventory" | "loading";
type AppView = { id: string } & (
  { kind: "publication"; snapshot: AppPublication } | { kind: "dynamic"; snapshot: DynamicPublication }
);

/** Reads an app's page. The kind it had last time is asked first; an unknown app is asked for both at once. */
async function getAppView(id: string, signal: AbortSignal): Promise<AppView | undefined> {
  const known = knownAppKind(id);
  let view: AppView | undefined;
  if (known === "static") view = await publicationView(id, signal) ?? await dynamicView(id, signal);
  else {
    const publication = known === "dynamic" ? undefined : publicationView(id, signal);
    // Awaited below, unless the app is dynamic.
    publication?.catch(() => undefined);
    view = await dynamicView(id, signal) ?? await (publication ?? publicationView(id, signal));
  }
  rememberAppKind(id, !view ? "other" : view.kind === "dynamic" ? "dynamic" : "static");
  return view;
}

async function dynamicView(id: string, signal: AbortSignal): Promise<AppView | undefined> {
  try {
    const snapshot = await readDynamicApp(id, signal);
    return { id: snapshot.appId, kind: "dynamic", snapshot };
  } catch (failure) {
    if (!(failure instanceof APIError) || failure.status !== 404) throw failure;
  }
}

async function publicationView(id: string, signal: AbortSignal): Promise<AppView | undefined> {
  try {
    const snapshot = await api.appPublication(id, signal);
    if (snapshot.kind !== "static_page" || !/^[0-9a-f]{64}$/.test(snapshot.version) || typeof snapshot.title !== "string" || !snapshot.title) {
      throw new Error("Invalid publication metadata");
    }
    return { id: snapshot.appId, kind: "publication", snapshot };
  } catch (failure) {
    if (!(failure instanceof APIError) || failure.status !== 404) throw failure;
  }
}

/**
 * The page of the opened app: reading it, closing it, and what went wrong. On phones the opened app is the selected
 * session, whose page closes to its conversation; the desktop opens an app beside the selected chat.
 */
export function useAppView({ app: current, selected, workspaceKey }: { app?: Session; selected: string; workspaceKey: number }) {
  const [appView, setAppView] = useState<AppView>();
  const [closedAppView, setClosedAppView] = useState<string>();
  const [appOpening, setAppOpening] = useState<{ id: string; stage: AppOpenStage; error?: string }>();
  const appRequest = useRef<{ id: string; stage: AppOpenStage; controller: AbortController }>(undefined);

  const cancelAppOpening = useCallback(() => {
    appRequest.current?.controller.abort();
    appRequest.current = undefined;
    setAppOpening(undefined);
  }, []);

  const beginAppOpening = useCallback((id: string, stage: AppOpenStage) => {
    const active = appRequest.current;
    if (active?.id === id && active.stage === stage) return;
    active?.controller.abort();
    const controller = new AbortController();
    appRequest.current = { id, stage, controller };
    setAppOpening({ id, stage });
    return controller;
  }, []);

  const readApp = useCallback(async (id: string) => {
    const controller = beginAppOpening(id, "loading");
    if (!controller) return;
    try {
      const next = await getAppView(id, controller.signal);
      if (controller.signal.aborted) return;
      if (next && next.id !== id) {
        setAppOpening({ id, stage: "loading", error: `服务返回的${term.app}与选择不一致。` });
        return;
      }
      setAppOpening(undefined);
      setAppView(next);
      // Without a page the app is its conversation.
      if (!next) setClosedAppView(id);
    } catch (failure) {
      if (controller.signal.aborted) return;
      setAppOpening({ id, stage: "loading", error: `暂时无法读取${term.app}，请重试。` });
    } finally {
      if (appRequest.current?.controller === controller) appRequest.current = undefined;
    }
  }, [beginAppOpening]);

  useEffect(() => cancelAppOpening, [selected, workspaceKey, cancelAppOpening]);

  useEffect(() => {
    if (current?.kind === "app" && closedAppView !== current.id) void readApp(current.id);
  }, [current?.id, current?.kind, closedAppView, readApp]);

  function closeAppView(id: string) {
    setAppView(undefined);
    setClosedAppView(id);
  }

  return {
    appView, setAppView, closedAppView, setClosedAppView, appOpening, setAppOpening, cancelAppOpening, beginAppOpening, readApp, closeAppView,
    isReading: (id: string) => appRequest.current?.id === id && appRequest.current.stage === "loading",
    finishAppOpening: (controller: AbortController) => { if (appRequest.current?.controller === controller) appRequest.current = undefined; },
  };
}
