import { useEffect, useId, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { APIError, api } from "@/client/api";
import type { ModelProvider, ModelRuntime, ServiceModelRole, ServiceModelSettings } from "@/client/api";
import { errorMessage } from "@/client/format";
import { BottomSheet, Spinner, sheetAction, sheetCancel } from "@/components/ui/bottom-sheet";
import { Check, ChevronsUpDown } from "@/components/ui/icons";
import { localSpeechProvider, modelOptions, runtimeName } from "@/features/models/model-options";
import { modelLabels } from "@/features/models/use-service-models";
import { cn } from "@/lib/utils";

type Choice = { kind: "runtime" | "provider" | "vendor"; id: string };

const speechRoles: ServiceModelRole[] = ["speech", "call", "synthesis", "video"];

/** Whether the role has a model to run on, its own or its parent's. */
export function roleReady(settings: ServiceModelSettings, role: ServiceModelRole) {
  const runtime = settings.assignments.find(({ id }) => id === role)?.effective.runtime;
  return Boolean(runtime && runtime !== "builtin") || Boolean(settings.roles.find(({ id }) => id === role)?.available);
}

const blank = { apiKey: "", name: "", baseUrl: "", models: "" };
const muted = "text-[#676c6c] dark:text-[#adadad]";

/**
 * First run without a model: pick an agent that is signed in on the service's computer, or a provider and its key.
 * The service then fills the other roles with that choice's preset models.
 */
export function ModelSetupCard({ done }: { done: () => void }) {
  return <div className="w-[min(100%,350px)] min-w-0 overflow-hidden rounded-[24px] border border-black/8 bg-white p-4 text-[#101010] shadow-[0_6px_24px_#0000000f] dark:border-white/10 dark:bg-[#232325] dark:text-[#f4f4f4] dark:shadow-none">
    <h3 className="text-[17px] leading-[22px] font-semibold">配置模型</h3>
    <p className={cn("mt-1 text-[13px] leading-[18px]", muted)}>{stored}</p>
    <ModelSetupForm role="main" action="开始使用" done={done} />
  </div>;
}

const stored = "设置只保存在运行 Sprout 的电脑上。";

/** iOS `ModelSetupSheet`: the choices of one role over the chat. */
export function ModelSetupSheet({ role, close, saved }: { role: ServiceModelRole; close: () => void; saved: (notice: string) => void }) {
  const [saving, setSaving] = useState(false);
  const name = modelLabels[role];
  return <BottomSheet title={`配置${name}`} description={stored} form locked={saving} close={close} data-testid="model-setup-sheet">
    <h2 aria-hidden="true" className="text-[22px] leading-7 font-bold">配置{name}</h2>
    <p aria-hidden="true" className={cn("mt-1 text-[13px] leading-[18px]", muted)}>{stored}</p>
    <ModelSetupForm role={role} action="保存" onSaving={setSaving} done={() => {
      close();
      saved(`已配置${name}`);
    }} />
    <button type="button" disabled={saving} className={cn(sheetCancel, "mt-1 w-full")} onClick={close}>取消</button>
  </BottomSheet>;
}

/** What can serve the role: signed-in agents, connections already added, and providers to add with a key. */
export function ModelSetupForm({ role, action, done, onSaving }: {
  role: ServiceModelRole; action: string; done: () => void; onSaving?: (saving: boolean) => void;
}) {
  const [settings, setSettings] = useState<ServiceModelSettings>();
  const [runtimes, setRuntimes] = useState<ModelRuntime[]>();
  const [picked, setPicked] = useState<Choice>();
  const [draft, setDraft] = useState(blank);
  const [model, setModel] = useState("");
  const [saving, setSaved] = useState(false);
  const [failure, setFailure] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    api.serviceModelSettings(signal).then(setSettings, () => { if (!signal.aborted) setFailure("暂时无法读取模型设置，请稍后再打开。"); });
    if (speechRoles.includes(role)) setRuntimes([]);
    // Asking the agents can take several seconds; the providers are offered meanwhile.
    else api.serviceRuntimes(false, signal).then((value) => setRuntimes(value.runtimes ?? []), () => { if (!signal.aborted) setRuntimes([]); });
    return () => controller.abort();
  }, [role]);

  const setSaving = (value: boolean) => { setSaved(value); onSaving?.(value); };
  const agents = runtimes?.filter(({ type, status, imageGeneration }) => type !== "builtin" && status === "ready" && (role !== "image" || imageGeneration)) ?? [];
  const added = settings ? modelOptions({ id: role, providerId: "" }, settings.providers, settings.accounts).choices
    .filter(({ available, models }) => available && models.length) : [];
  const vendors = settings?.vendors?.filter(({ roles }) => roles.includes(role)) ?? [];
  const choice: Choice | undefined = picked ?? (agents[0] ? { kind: "runtime", id: agents[0].name }
    : runtimes && added[0] && { kind: "provider", id: added[0].id });
  const provider = choice?.kind === "provider" ? added.find(({ id }) => id === choice.id) : undefined;
  const chosen = provider && (provider.models.some(({ id }) => id === model) ? model : provider.models[0].id);
  const vendor = choice?.kind === "vendor" ? vendors.find(({ id }) => id === choice.id) : undefined;
  const names = draft.models.split(/[,，\n]/).map((item) => item.trim()).filter(Boolean);
  const complete = Boolean(settings && (choice?.kind === "runtime" || provider
    || (vendor && (vendor.custom ? draft.name.trim() && draft.baseUrl.trim() && names.length : draft.apiKey.trim()))));

  function pick(next: Choice) {
    setPicked(next);
    setDraft(blank);
    setModel("");
    setFailure("");
  }

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!complete || saving || !choice) return;
    setSaving(true);
    setFailure("");
    const signal = AbortSignal.timeout(30_000);
    try {
      // Another device may have changed the settings since this card was shown.
      const latest = await api.serviceModelSettings(signal);
      const { revision } = latest;
      if (roleReady(latest, role)) return done();
      if (choice.kind === "runtime") {
        const modelId = runtimes?.find(({ name }) => name === choice.id)?.models?.[0]?.id;
        if (role === "main") await api.setOnboardingModel(revision, choice.id, signal);
        else if (role === "image") await api.assignServiceModel(role, revision, { runtime: choice.id }, signal);
        else await api.assignServiceModel(role as "background", revision, { runtime: choice.id, modelId }, signal);
      } else if (provider && chosen) await api.setServiceModel(role, revision, provider.id, chosen, signal);
      else if (vendor) {
        const saved = await api.addModelAccount({
        revision, vendorId: vendor.id, apiKey: draft.apiKey.trim(),
        ...(vendor.custom && { name: draft.name.trim(), baseUrl: draft.baseUrl.trim(), protocol: "chat_completions" as const, models: names }),
        }, signal);
        // Added, but without a preset for this role: its models are now among the choices.
        if (!roleReady(saved.settings, role)) {
          setSettings(saved.settings);
          setPicked(undefined);
          setDraft(blank);
          setFailure("提供商已添加，请再选择一个模型。");
          return setSaving(false);
        }
      }
      done();
    } catch (error) {
      // 409: a model was configured somewhere else in the meantime.
      if (error instanceof APIError && error.status === 409) return done();
      setFailure(error instanceof APIError ? runtimeProblems[error.message] ?? errorMessage(error) : "暂时无法确认结果，请稍后再试。");
      setSaving(false);
    }
  }

  const input = (name: keyof typeof blank) => ({
    value: draft[name], disabled: saving,
    onChange: (event: { target: { value: string } }) => { setDraft({ ...draft, [name]: event.target.value }); setFailure(""); },
  });

  return <form autoComplete="off" data-testid="onboarding-model-setup" onSubmit={(event) => void save(event)}
    className="min-w-0 text-start">
    {(!runtimes || agents.length > 0) && <Choices title="已登录的智能体">
      {!runtimes ? <p role="status" className={cn("flex min-h-12 items-center gap-2 px-3.5 text-[15px]", muted)}><Spinner />正在检测</p>
        : agents.map((agent) => <Option key={agent.name} title={runtimeName(agent.name, runtimes)} detail="使用已有的订阅" disabled={saving}
          selected={choice?.kind === "runtime" && choice.id === agent.name} pick={() => pick({ kind: "runtime", id: agent.name })} />)}
    </Choices>}
    {added.length > 0 && <Choices title={added.every(({ id }) => id === localSpeechProvider) ? "本机模型" : "已添加的模型"}>
      {added.map((item) => <Option key={item.id} title={item.name} detail={providerDetail(item)} disabled={saving}
        selected={provider?.id === item.id} pick={() => pick({ kind: "provider", id: item.id })}>
        {item.models.length > 1 && <ModelPick models={item.models} value={chosen ?? ""} disabled={saving} change={setModel} />}
      </Option>)}
    </Choices>}
    {vendors.length > 0 && <Choices title={added.length ? "添加提供商" : "模型提供商"}>
      {vendors.map(({ id, name, custom }) => <Option key={id} title={custom ? "其他提供商" : name} disabled={saving}
        selected={vendor?.id === id} pick={() => pick({ kind: "vendor", id })}>
        {custom && <>
          <Entry label="名称" placeholder="例如 DeepSeek" {...input("name")} />
          <Entry label="服务地址" type="url" placeholder="https://api.example.com/v1" {...input("baseUrl")} />
          <Entry label="模型名称" placeholder="例如 deepseek-chat" {...input("models")} />
        </>}
        <Entry label="密钥" type="password" autoComplete="new-password" placeholder={vendor?.keyHint ?? "从提供商控制台复制"} {...input("apiKey")} />
      </Option>)}
    </Choices>}
    {failure && <p role="alert" className="mt-3 text-[13px] leading-[18px] text-[#c02038] dark:text-[#ff5a66]">{failure}</p>}
    <button type="submit" disabled={!complete || saving} data-testid="onboarding-model-save" className={cn(sheetAction, "mt-4 w-full")}>
      {saving ? choice?.kind === "vendor" ? "正在验证密钥…" : "正在配置…" : action}
    </button>
  </form>;
}

const providerDetail = ({ id, models }: ModelProvider) =>
  id === localSpeechProvider ? "首次使用需要下载约 1 GB" : models.length === 1 ? models[0].id : undefined;

function ModelPick({ models, value, disabled, change }: { models: { id: string }[]; value: string; disabled: boolean; change: (id: string) => void }) {
  const id = useId();
  return <div>
    <label htmlFor={id} className={cn("mb-1 block text-[13px] leading-[18px]", muted)}>模型</label>
    <span className="relative block">
      <select id={id} value={value} disabled={disabled} onChange={(event) => change(event.target.value)}
        className="h-11 w-full min-w-0 appearance-none truncate rounded-[12px] border border-black/10 bg-white ps-3 pe-9 text-[16px] outline-none focus-visible:border-[#0264d4] focus-visible:ring-2 focus-visible:ring-[#0264d4]/20 dark:border-white/12 dark:bg-[#1c1c1e]">
        {models.map((item) => <option key={item.id}>{item.id}</option>)}
      </select>
      <ChevronsUpDown aria-hidden="true" className={cn("pointer-events-none absolute end-3 top-3.5 size-4", muted)} />
    </span>
  </div>;
}

const runtimeProblems: Record<string, string> = {
  not_installed: "这台电脑上没有安装它。", not_logged_in: "它还没有登录。",
  probe_timeout: "检测超时，请稍后再试。", probe_failed: "暂时无法使用它，请换一个。",
};

function Choices({ title, children }: { title: string; children: ReactNode }) {
  return <fieldset className="mt-4 min-w-0">
    <legend className={cn("mb-1.5 px-1 text-[13px] leading-[18px]", muted)}>{title}</legend>
    <div className="divide-y divide-black/6 overflow-hidden rounded-[16px] bg-[#f4f4f5] dark:divide-white/8 dark:bg-white/6">{children}</div>
  </fieldset>;
}

function Option({ title, detail, selected, disabled, pick, children }: {
  title: string; detail?: string; selected: boolean; disabled: boolean; pick: () => void; children?: ReactNode;
}) {
  return <div className="min-w-0">
    <button type="button" aria-pressed={selected} disabled={disabled} onClick={() => { if (!selected) pick(); }}
      className="flex min-h-12 w-full items-center gap-3 px-3.5 py-2 text-start outline-none focus-visible:ring-2 focus-visible:ring-sky-700 focus-visible:ring-inset disabled:opacity-60">
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[16px] leading-[21px]">{title}</span>
        {detail && <span className={cn("block text-[13px] leading-[17px]", muted)}>{detail}</span>}
      </span>
      <span aria-hidden="true" className={cn("grid size-[22px] shrink-0 place-items-center rounded-full transition-colors",
        selected ? "bg-[#0264d4] text-white" : "border-[1.5px] border-black/18 dark:border-white/25")}>
        {selected && <Check className="size-3.5" strokeWidth={3} />}</span>
    </button>
    {selected && children && <div className="flex flex-col gap-2 px-3.5 pb-3.5 motion-safe:animate-[sprout-fade-in_200ms_ease-out]">{children}</div>}
  </div>;
}

function Entry({ label, ...props }: { label: string } & React.ComponentProps<"input">) {
  const id = useId();
  return <div>
    <label htmlFor={id} className={cn("mb-1 block text-[13px] leading-[18px]", muted)}>{label}</label>
    <input id={id} spellCheck={false} autoCapitalize="none" {...props}
      className="h-11 w-full min-w-0 rounded-[12px] border border-black/10 bg-white px-3 text-[16px] outline-none placeholder:text-[#8a8f8f] focus-visible:border-[#0264d4] focus-visible:ring-2 focus-visible:ring-[#0264d4]/20 dark:border-white/12 dark:bg-[#1c1c1e]" />
  </div>;
}
