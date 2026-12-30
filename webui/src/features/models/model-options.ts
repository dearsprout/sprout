import type { LocalSpeech, ModelAccount, ModelProvider, ModelRuntime, ModelSelection, ServiceModel, ServiceModelSettings } from "@/client/api";

// Match GET /models. Discovery lists may also contain non-chat models.
export function activeTextModels(snapshot: ServiceModelSettings) {
  const ids = ["main", "background", "summary"].map((id) => {
    const effective = snapshot.assignments.find((a) => a.id === id)?.effective;
    return effective?.runtime && effective.runtime !== "builtin" ? effective.modelId : snapshot.roles.find((r) => r.id === id)?.modelId;
  });
  return [...new Set(ids.filter((id): id is string => Boolean(id)))];
}

export function modelOptions(role: Pick<ServiceModel, "id" | "providerId">, providers: ModelProvider[], accounts: ModelAccount[] = []) {
  const offered = providers.filter((provider) => provider.roles.includes(role.id));
  // Grouped under the account's name; a connection keeps its own when one account serves this role twice.
  const choices = offered.map((provider) => {
    const account = accounts.find(({ providerIds }) => providerIds.includes(provider.id));
    const alone = account && offered.filter(({ id }) => account.providerIds.includes(id)).length === 1;
    return alone ? { ...provider, name: account.name } : provider;
  });
  return { choices, provider: choices.find((item) => item.id === role.providerId) };
}

export const localSpeechProvider = "local_qwen_asr";
/** Still on its way to ready, so worth asking again. */
export const localSpeechPending = (local?: LocalSpeech) => Boolean(local?.selected && !["ready", "failed", "unsupported"].includes(local.state));

export function localSpeechText({ state, downloadedBytes, totalBytes }: LocalSpeech) {
  if (state === "downloading") return `正在下载 ${totalBytes ? Math.floor(downloadedBytes / totalBytes * 100) : 0}%`;
  return { not_downloaded: "等待下载", verifying: "正在校验", preparing: "正在准备", ready: "已就绪", failed: "未完成", unsupported: "不支持" }[state];
}

const runtimeTitles: Record<string, string> = { builtin: "Sprout 内置", codex: "Codex", qoder: "Qoder", antigravity: "Antigravity" };

export function runtimeName(name: string | undefined, runtimes: ModelRuntime[]) {
  if (!name) return runtimeTitles.builtin;
  const runtime = runtimes.find((item) => item.name === name);
  const title = runtimeTitles[runtime?.type ?? name] ?? name;
  // Several entries of one kind are told apart by name.
  return runtime && runtimes.filter(({ type }) => type === runtime.type).length > 1 ? `${title}（${name}）` : title;
}

export function runtimeModelName(selection: ModelSelection, runtimes: ModelRuntime[]) {
  const runtime = runtimes.find(({ name, type }) => name === selection.runtime && type !== "builtin");
  return runtime?.models?.find(({ id }) => id === selection.modelId)?.name ?? selection.modelId;
}
