import { useCallback, useEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { AssignedModelRole, LocalSpeech, ModelRuntime, ModelSelection, ServiceModel, ServiceModelRole, ServiceModelSettings } from "@/client/api";
import { recheckDictation } from "@/features/voice/dictation-support";
import { localSpeechPending } from "./model-options";
import type { ServiceStatus } from "@/features/connection/use-service-connection";

export const modelLabels: Record<ServiceModelRole, string> = {
  main: "主对话", background: "后台任务", feed: "动态", organize: "目标整理", summary: "摘要", browser: "浏览",
  speech: "听写", call: "实时通话", synthesis: "播报", image: "图像生成", video: "视频生成",
};

const reasons: Record<string, string> = {
  not_installed: "这台电脑上没有安装它。", not_logged_in: "它还没有登录。",
  probe_timeout: "检测超时，请稍后重试。", probe_failed: "暂时无法使用它，请稍后重试。",
  model_not_found: "它不再提供这个模型。", thinking_unsupported: "这个模型不支持所选的思考强度。",
  thinking_unknown: "暂时无法确认这个模型支持的思考强度。", builtin_unavailable: "请先添加模型提供商。",
};

type AccountChange = { settings: ServiceModelSettings };

/** The service's model settings. Every write carries the revision it was based on; a conflict is reread, never retried. */
export function useServiceModels({ streamConnected, serviceStatus, onSnapshot }: {
  streamConnected: boolean;
  serviceStatus: ServiceStatus;
  onSnapshot: (snapshot: ServiceModelSettings) => void;
}) {
  const [snapshot, setSnapshot] = useState<ServiceModelSettings>();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState<ServiceModelRole | "account">();
  const [loadError, setLoadError] = useState("");
  const [notice, setNotice] = useState("");
  // Kept across saves, whose answers leave them out.
  const [runtimes, setRuntimes] = useState<ModelRuntime[]>([]);
  const [runtimesState, setRuntimesState] = useState<"reading" | "read" | "failed">("reading");
  const runtimesRead = useRef<AbortController>(undefined);
  const operation = useRef<AbortController>(undefined);
  const connection = useRef({ streamConnected, serviceStatus });

  const applySnapshot = useCallback((value: ServiceModelSettings) => {
    setSnapshot(value);
    onSnapshot(value);
    recheckDictation();
  }, [onSnapshot]);

  const refresh = useCallback(async (force = false) => {
    if (operation.current) return;
    const controller = new AbortController();
    operation.current = controller;
    setLoading(true);
    setLoadError("");
    if (force) setNotice("");
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
      const value = force ? await api.refreshServiceModels(signal) : await api.serviceModelSettings(signal);
      if (!controller.signal.aborted) applySnapshot(value);
    } catch {
      if (!controller.signal.aborted) setLoadError("无法读取模型设置，请重试。");
    } finally {
      if (operation.current === controller) {
        operation.current = undefined;
        setLoading(false);
      }
    }
  }, [applySnapshot]);

  useEffect(() => {
    void refresh();
    const foreground = () => { if (!document.hidden) void refresh(); };
    document.addEventListener("visibilitychange", foreground);
    window.addEventListener("focus", foreground);
    window.addEventListener("online", foreground);
    return () => {
      document.removeEventListener("visibilitychange", foreground);
      window.removeEventListener("focus", foreground);
      window.removeEventListener("online", foreground);
      operation.current?.abort();
      operation.current = undefined;
    };
  }, [refresh]);

  useEffect(() => {
    const previous = connection.current;
    connection.current = { streamConnected, serviceStatus };
    const recoveredStream = streamConnected && !previous.streamConnected;
    const recoveredService = serviceStatus === "ready" && (previous.serviceStatus === "unconnected" || previous.serviceStatus === "disconnected");
    if (recoveredStream || recoveredService) void refresh();
  }, [streamConnected, serviceStatus, refresh]);

  /** Runs beside the settings, so a slow agent never blocks them. */
  const readRuntimes = useCallback(async (force = false) => {
    if (runtimesRead.current) return;
    const controller = new AbortController();
    runtimesRead.current = controller;
    setRuntimesState("reading");
    try {
      const value = await api.serviceRuntimes(force, AbortSignal.any([controller.signal, AbortSignal.timeout(25000)]));
      if (controller.signal.aborted) return;
      setRuntimes(value.runtimes ?? []);
      setRuntimesState("read");
    } catch {
      if (!controller.signal.aborted) setRuntimesState("failed");
    } finally {
      if (runtimesRead.current === controller) runtimesRead.current = undefined;
    }
  }, []);

  useEffect(() => () => { runtimesRead.current?.abort(); runtimesRead.current = undefined; }, []);

  const pending = localSpeechPending(snapshot?.localSpeech);
  const applyLocal = useCallback((local: LocalSpeech) => setSnapshot((now) => now && { ...now, localSpeech: local }), []);
  // Follows the download without rereading every provider.
  useEffect(() => {
    if (!pending) return;
    const controller = new AbortController();
    let timer = 0;
    const next = () => { timer = window.setTimeout(() => {
      if (document.hidden) return next();
      api.localSpeech(controller.signal).then((local) => { if (!controller.signal.aborted) applyLocal(local); }, () => undefined)
        .finally(() => { if (!controller.signal.aborted) next(); });
    }, 1500); };
    next();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [applyLocal, pending]);

  /** Retries or deletes the local dictation model, or saves its words. */
  async function changeLocalSpeech(send: (revision: number, signal: AbortSignal) => Promise<LocalSpeech>) {
    let done = false;
    await write("speech", async (revision, signal) => {
      const local = await send(revision, signal);
      done = true;
      return { ...snapshot!, revision: local.revision, localSpeech: local };
    });
    return done;
  }

  async function selectModel(role: ServiceModel, providerId: string, modelId: string) {
    if (role.editable && modelId) await write(role.id, (revision, signal) => api.setServiceModel(role.id, revision, providerId, modelId, signal));
  }

  /** Chooses what runs the role, with its model and thinking level. */
  async function assign(role: AssignedModelRole, selection: ModelSelection) {
    await write(role, (revision, signal) => api.assignServiceModel(role, revision, selection, signal));
  }

  async function write(role: ServiceModelRole, send: (revision: number, signal: AbortSignal) => Promise<ServiceModelSettings>) {
    if (!snapshot || operation.current || loadError) return;
    const controller = new AbortController();
    operation.current = controller;
    let reload = false;
    setSaving(role);
    setNotice("");
    try {
      const value = await send(snapshot.revision, AbortSignal.any([controller.signal, AbortSignal.timeout(20000)]));
      if (!controller.signal.aborted) applySnapshot(value);
    } catch (failure) {
      if (controller.signal.aborted) return;
      if (failure instanceof APIError && failure.status === 409) {
        setNotice("模型设置已在别处更新，请核对后重新选择。");
        reload = true;
      } else if (failure instanceof APIError && failure.status < 500) {
        setNotice(modelLabels[role] + "未保存 · " + (reasons[failure.code ?? ""] ?? failure.message));
      } else {
        setLoadError("无法确认保存结果，请刷新核对。");
      }
    } finally {
      if (operation.current === controller) {
        operation.current = undefined;
        setSaving(undefined);
        if (reload) void refresh();
      }
    }
  }

  /** Adds, re-keys or deletes a provider account. The thrown message is ready to show. */
  async function changeAccounts<T extends AccountChange>(change: (revision: number, signal: AbortSignal) => Promise<T>): Promise<T> {
    if (!snapshot || operation.current || loadError) throw new Error("模型设置尚未就绪，请稍后重试。");
    const controller = new AbortController();
    operation.current = controller;
    let reload = false;
    setSaving("account");
    try {
      const saved = await change(snapshot.revision, AbortSignal.any([controller.signal, AbortSignal.timeout(20000)]));
      if (!controller.signal.aborted) applySnapshot(saved.settings);
      return saved;
    } catch (failure) {
      if (failure instanceof APIError && failure.status < 500 && failure.status !== 409) throw failure;
      reload = true;
      throw new Error(failure instanceof APIError && failure.status === 409
        ? "模型设置已在别处更新，请核对后重试。" : "暂时无法确认结果，请核对后重试。");
    } finally {
      if (operation.current === controller) {
        operation.current = undefined;
        setSaving(undefined);
        if (reload) void refresh();
      }
    }
  }

  return { snapshot, runtimes, runtimesState, readRuntimes, assign, changeLocalSpeech, loading, saving, loadError, notice, busy: loading || Boolean(saving) || Boolean(loadError), refresh, selectModel, changeAccounts };
}

export type ServiceModels = ReturnType<typeof useServiceModels>;
