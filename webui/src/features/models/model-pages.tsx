import { Check, ChevronRight, X } from "@/components/ui/icons";
import { useCallback, useEffect, useState } from "react";
import type { ComponentProps, FormEvent, ReactNode } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api } from "@/client/api";
import type { ModelAccount, ModelAssignment, ModelProvider, ModelQuota, ModelRuntime, ModelSelection, ModelUsage, PagedModelRole, ServiceModel, ServiceModelRole, ServiceModelSettings, TextModelRole } from "@/client/api";
import { errorMessage } from "@/client/format";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { OptionRow } from "@/components/ui/option-row";
import { cn } from "@/lib/utils";
import { QuotaBar, accountQuota, runtimeQuota } from "./quota";
import { localSpeechProvider, localSpeechText, modelOptions, runtimeModelName, runtimeName } from "./model-options";
import type { ServiceStatus } from "@/features/connection/use-service-connection";
import { modelLabels, useServiceModels } from "./use-service-models";
import type { ServiceModels } from "./use-service-models";

export type ModelPage = "serviceModels" | "modelRole" | "runtimes" | "modelAccount" | "newModelAccount";

const muted = "text-[#676c6c] dark:text-[#adadad]";
const footnote = "px-1 text-[13px] leading-[18px] text-stone-600 dark:text-[#adadad]";
const problem = "px-1 text-[13px] leading-[18px] text-[#d9534f]";
const rowBase = "flex min-h-[54px] w-full items-center justify-between gap-3 py-2 text-start text-[17px]";
const actionRow = cn(rowBase, "focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-sky-700 disabled:cursor-not-allowed disabled:opacity-50 dark:focus-visible:outline-sky-400");

function Group({ title, notes = [], children }: { title: string; notes?: (string | undefined)[]; children: ReactNode }) {
  return <section aria-label={title} className="flex flex-col gap-2">
    <h2 className="px-1 text-[15px] font-semibold">{title}</h2>
    <div className="divide-y divide-black/8 overflow-hidden rounded-[21px] bg-white px-[18px] dark:divide-white/12 dark:bg-[#262626]">{children}</div>
    {notes.filter(Boolean).map((note) => <p key={note} className={cn(footnote, "wrap-anywhere")}>{note}</p>)}
  </section>;
}

function Row({ label, detail, children }: { label: string; detail?: string; children?: ReactNode }) {
  return <div className={rowBase}>
    <Label label={label} detail={detail} />
    <span className={cn("min-w-0 text-end wrap-anywhere tabular-nums", muted)}>{children}</span>
  </div>;
}

function Label({ label, detail, grow, short }: { label: string; detail?: string; grow?: boolean; short?: boolean }) {
  return <span className={grow ? "min-w-0 flex-1" : "max-w-[65%] shrink-0"}>
    <span className="block wrap-anywhere">{label}</span>
    {detail && <span className={cn("block text-[13px] leading-[18px]", short && "truncate", muted)}>{detail}</span>}
  </span>;
}

/** `short` keeps a long detail on one line. */
function LinkRow({ label, detail, value, short, ...button }: { label: string; detail?: string; value?: string; short?: boolean } & ComponentProps<"button">) {
  return <button type="button" {...button} className={actionRow}>
    <Label grow short={short} label={label} detail={detail} />
    <span className={cn("flex min-w-0 shrink-0 items-center gap-1.5", muted)}>
      {value && <span className="max-w-[180px] truncate">{value}</span>}
      <ChevronRight aria-hidden="true" className="size-4 shrink-0 rtl:rotate-180" strokeWidth={1.65} />
    </span>
  </button>;
}

function Field({ label, ...input }: { label: string } & ComponentProps<"input">) {
  return <label className="flex flex-col gap-0.5 py-2.5">
    <span className={cn("text-[13px]", muted)}>{label}</span>
    <input autoComplete="off" autoCapitalize="none" spellCheck={false} {...input}
      className="h-7 w-full min-w-0 bg-transparent text-[17px] outline-none placeholder:text-stone-400 disabled:opacity-50 dark:placeholder:text-[#7a7a7a]" />
  </label>;
}

/** 服务配置 › 模型: the entries below the connection. */
export function ServiceModelLinks({ model, ready, open }: { model?: string; ready: boolean; open: (page: ModelPage) => void }) {
  return <Group title="模型" notes={[ready ? undefined : "连接服务后可管理模型。"]}>
    <LinkRow label="运行时" detail="模型提供商，以及本机智能体的登录和额度" disabled={!ready} data-settings-row="runtimes" onClick={() => open("runtimes")} />
    <LinkRow label="模型配置" detail="对话、任务和语音使用的模型" value={model} disabled={!ready} data-settings-row="serviceModels" onClick={() => open("serviceModels")} />
  </Group>;
}

/** One component for these pages, so moving between them keeps the settings that were read. */
export function ModelPages({ page, account, role, openAccount, openRole, open, close, ...source }: {
  page: ModelPage;
  account?: string;
  role?: PagedModelRole;
  openRole: (role: PagedModelRole) => void;
  openAccount: (account: ModelAccount) => void;
  open: (page: ModelPage) => void;
  close: () => void;
  streamConnected: boolean;
  serviceStatus: ServiceStatus;
  onSnapshot: (snapshot: ServiceModelSettings) => void;
}) {
  const models = useServiceModels(source);
  const { snapshot, loading, loadError, notice } = models;
  const { readRuntimes } = models;
  const usesRuntimes = page === "serviceModels" || page === "modelRole" || page === "runtimes";
  useEffect(() => { if (usesRuntimes) void readRuntimes(); }, [page, readRuntimes, usesRuntimes]);
  const current = snapshot?.accounts?.find(({ id }) => id === account);
  const assignment = snapshot?.assignments.find(({ id }) => id === role);
  return <>
    {!snapshot && loading && <Loading page label="正在读取模型设置" />}
    {loadError && <div className="flex flex-col items-start gap-2">
      <Failure message={loadError} />
      <Button type="button" size="sm" variant="secondary" disabled={loading} onClick={() => void models.refresh()}>重试</Button>
    </div>}
    {notice && <p role="alert" className={problem}>{notice}</p>}
    {snapshot && page === "serviceModels" && <RoleGroups models={models} snapshot={snapshot} openRole={openRole} />}
    {snapshot?.localSpeech && page === "modelRole" && role === "speech" && <SpeechRole models={models} snapshot={snapshot} />}
    {snapshot && page === "modelRole" && assignment && (assignment.id === "image"
      ? <ImageRole assignment={assignment} models={models} snapshot={snapshot} />
      : <Role key={assignment.id} role={assignment.id} assignment={assignment} models={models} snapshot={snapshot} />)}
    {snapshot?.accounts && page === "runtimes" && <Accounts snapshot={snapshot} busy={models.busy} openAccount={openAccount} add={() => open("newModelAccount")} />}
    {snapshot && page === "runtimes" && <Runtimes models={models} snapshot={snapshot} />}
    {snapshot && !usesRuntimes && !snapshot.accounts && <p className={footnote}>当前服务版本不支持管理提供商。</p>}
    {snapshot?.accounts && page === "modelAccount" && (current
      ? <Account key={current.id} account={current} providers={snapshot.providers} models={models} close={close} />
      : <p className={footnote}>这个提供商已不存在。</p>)}
    {snapshot?.accounts && page === "newModelAccount" && <NewAccount snapshot={snapshot} models={models} close={close} />}
  </>;
}

const roleGroups: { title: string; roles: ServiceModelRole[] }[] = [
  { title: "语音", roles: ["call", "speech", "synthesis"] },
  { title: "图像和视频", roles: ["image", "video"] },
];

const textRoles: TextModelRole[] = ["main", "background", "feed", "organize", "summary", "browser"];
const roleNotes: Record<TextModelRole, string> = {
  main: "用于主聊、旁聊和目标讨论。其他岗位默认跟随它。",
  background: "用于定时任务、研究、灵感和应用搭建。动态、目标整理和浏览默认跟随它。",
  feed: "用于编写动态。", organize: "用于整理目标进展和记忆。",
  summary: "用于生成标题、活动说明和通话摘要。", browser: "用于在浏览器中操作网页。",
};
const thinkingLabels: Record<string, string> = {
  default: "默认", none: "关闭", disabled: "关闭", minimal: "极低", low: "低", medium: "中", high: "高", xhigh: "很高", max: "最高",
};
const isExternal = ({ effective }: ModelAssignment) => Boolean(effective.runtime) && effective.runtime !== "builtin";
const resetTime = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });

function runtimeStatus(runtime: ModelRuntime) {
  if (runtime.status === "ready" && runtime.paused) return runtime.resumeAt ? `额度已用完，${resetTime.format(new Date(runtime.resumeAt))} 后重试` : "额度已用完";
  return { ready: "已登录", not_installed: "未安装", not_logged_in: "未登录", probe_timeout: "检测超时" }[runtime.status] ?? "检测失败";
}

function runtimeGuidance({ status, type }: ModelRuntime) {
  if (status === "not_installed") return "在运行 Sprout 的电脑上安装并登录后，重新检测。";
  if (status !== "not_logged_in") return undefined;
  if (type === "codex") return "在运行 Sprout 的电脑上打开终端，执行 codex login，登录后重新检测。";
  if (type === "qoder") return "在运行 Sprout 的电脑上打开终端，执行 qodercli login，登录后重新检测。";
  return "在运行 Sprout 的电脑上打开终端，执行 agy，按提示登录后重新检测。";
}

function Runner({ id, label, detail, selected, saving, disabled, choose }: {
  id: string; label: string; detail?: string; selected: boolean; saving: boolean; disabled: boolean; choose?: () => void;
}) {
  return <button type="button" aria-pressed={selected} className={actionRow} disabled={disabled || (!choose && !selected)} data-runtime-choice={id}
    onClick={() => { if (!selected) choose?.(); }}>
    <Label grow label={label} detail={detail} />
    {selected && (saving ? <span className={cn("text-[15px]", muted)}>正在保存…</span> : <Check aria-hidden="true" className="size-5 shrink-0" strokeWidth={2} />)}
  </button>;
}

/** Shown until the installed agents are known. */
function RuntimesPending({ models }: { models: ServiceModels }) {
  if (models.runtimes.length) return null;
  return models.runtimesState === "failed"
    ? <button type="button" className={actionRow} onClick={() => void models.readRuntimes()}>检测失败，点按重试</button>
    : <Row label="正在检测本机的智能体…" />;
}

/** Pictures come from an added provider or from an agent's subscription, which picks its own model. */
function ImageRole({ assignment, models, snapshot }: { assignment: ModelAssignment; models: ServiceModels; snapshot: ServiceModelSettings }) {
  const { runtimes, saving } = models;
  const { explicit } = assignment;
  const external = isExternal(assignment);
  const disabled = models.busy || !assignment.editable;
  const own = snapshot.roles.find(({ id }) => id === "image");
  const name = runtimeName(explicit.runtime, runtimes);
  return <>
    <Group title="生成方式" notes={["用于聊天配图、头像和应用里的图片。"]}>
      <Runner id="builtin" label="图片服务" detail="使用已添加的模型提供商" selected={!external} saving={saving === "image"} disabled={disabled}
        choose={() => void models.assign("image", {})} />
      {runtimes.filter(({ type }) => type !== "builtin").map((item) => <Runner key={item.name} id={item.name} label={runtimeName(item.name, runtimes)}
        detail={item.imageGeneration ? item.paused ? runtimeStatus(item) : "使用订阅额度" : item.imageGenerationReason}
        selected={explicit.runtime === item.name} saving={saving === "image"} disabled={disabled}
        choose={item.imageGeneration ? () => void models.assign("image", { runtime: item.name }) : undefined} />)}
      <RuntimesPending models={models} />
    </Group>
    {external && <p className={footnote}>{name} 会自动选择生图模型，每张图计入它的订阅额度。额度用完后不会改用图片服务。</p>}
    {!external && own && <Group title="模型">
      <RoleRow key={snapshot.revision} title="模型" role={own} providers={snapshot.providers} accounts={snapshot.accounts} busy={saving === "image"} disabled={models.busy}
        select={(provider, model) => void models.selectModel(own, provider, model)} />
    </Group>}
  </>;
}

const size = new Intl.NumberFormat("zh-CN", { style: "unit", unit: "gigabyte", maximumFractionDigits: 2 });

/** Dictation runs with an added provider, or on the service's own computer after a download. */
function SpeechRole({ models, snapshot }: { models: ServiceModels; snapshot: ServiceModelSettings }) {
  const { saving } = models;
  const [word, setWord] = useState("");
  const [deleting, setDeleting] = useState(false);
  const own = snapshot.roles.find(({ id }) => id === "speech");
  const local = snapshot.localSpeech!;
  const localModel = snapshot.providers.find(({ id }) => id === localSpeechProvider)?.models[0]?.id;
  const providers = snapshot.providers.filter(({ id }) => id !== localSpeechProvider);
  const first = providers.find((item) => item.roles.includes("speech") && item.available && item.models.length);
  const busy = saving === "speech";
  if (!own) return null;
  const words = local.vocabulary ?? [];
  const disabled = models.busy || !own.editable;
  const pending = local.selected && local.state !== "ready" && local.state !== "failed";

  async function saveWords(next: string[]) {
    return models.changeLocalSpeech((revision, signal) => api.setSpeechVocabulary(revision, next, signal));
  }
  async function add(event: FormEvent) {
    event.preventDefault();
    if (word.trim() && await saveWords([...words, word.trim()])) setWord("");
  }

  return <>
    <Group title="识别方式">
      <Runner id="local" label="本机识别" detail={local.supported ? "录音只发到运行 Sprout 的电脑，不使用云端额度" : local.reason} selected={local.selected} saving={busy}
        disabled={disabled} choose={local.supported && localModel ? () => void models.selectModel(own, localSpeechProvider, localModel) : undefined} />
      <Runner id="online" label="在线服务" detail={first ? "使用已添加的模型提供商" : "请先添加支持听写的提供商"} selected={!local.selected} saving={busy}
        disabled={disabled} choose={first && (() => void models.selectModel(own, first.id, first.models[0].id))} />
    </Group>
    {!local.selected && <Group title="模型">
      <RoleRow key={snapshot.revision} title="模型" role={own} providers={providers} accounts={snapshot.accounts} busy={busy} disabled={models.busy}
        select={(provider, model) => void models.selectModel(own, provider, model)} />
    </Group>}
    {(local.selected || local.diskBytes > 0) && <Group title="本机模型" notes={[
      pending ? "首次准备期间继续使用原来的听写服务。可以离开本页，下载不会中断。" : undefined,
      local.selected ? undefined : "删除后再次使用时需要重新下载。常用词会保留。"]}>
      <div className="py-2">
        <div className="flex min-h-[38px] items-center justify-between gap-3 text-[17px]">
          <Label label="Qwen3-ASR 0.6B" detail={local.diskBytes > 0 ? `占用 ${size.format(local.diskBytes / 1e9)}` : `需要下载 ${size.format(local.totalBytes / 1e9)}`} />
          <span role="status" className={cn("tabular-nums", muted)}>{local.selected || local.state === "ready" ? localSpeechText(local) : "未使用"}</span>
        </div>
        {local.selected && local.state === "downloading" && <span aria-hidden="true" className="my-1.5 block h-1 overflow-hidden rounded-full bg-black/8 dark:bg-white/12">
          <span className="block h-full rounded-full bg-[#111112] dark:bg-[#f4f4f4]" style={{ width: `${Math.min(100, local.downloadedBytes / (local.totalBytes || 1) * 100)}%` }} />
        </span>}
        {local.selected && local.state === "failed" && <p className={cn("pb-1 text-[13px] leading-[18px]", problem, "px-0")}>{local.reason}</p>}
      </div>
      {local.selected && local.state === "failed" && <button type="button" className={actionRow} disabled={models.busy}
        onClick={() => void models.changeLocalSpeech(api.retryLocalSpeech)}>重试</button>}
      {!local.selected && <button type="button" className={cn(actionRow, "text-[#c02038] dark:text-[#ff5a66]")} disabled={models.busy} onClick={() => setDeleting(true)}>删除本机模型</button>}
    </Group>}
    {local.selected && <form autoComplete="off" onSubmit={(event) => void add(event)}>
      <Group title="常用词" notes={["添加人名和术语，识别会更准。助理的名字和 Sprout 已自动包含。最多 32 个。"]}>
        {words.map((item) => <div key={item} className={rowBase}>
          <span className="min-w-0 wrap-anywhere">{item}</span>
          <button type="button" aria-label={`移除${item}`} disabled={models.busy} onClick={() => void saveWords(words.filter((other) => other !== item))}
            className={cn("-me-2 grid size-10 shrink-0 place-items-center rounded-full disabled:opacity-50", muted)}><X aria-hidden="true" className="size-4" strokeWidth={1.8} /></button>
        </div>)}
        {words.length < 32 && <Field label="添加" aria-label="添加常用词" value={word} maxLength={32} placeholder="例如：陈思远" enterKeyHint="done" onChange={(event) => setWord(event.target.value)} />}
        {word.trim() && <button type="submit" className={actionRow} disabled={models.busy}>添加</button>}
      </Group>
    </form>}
    {deleting && <ConfirmSheet title="删除本机模型？" message={`会释放 ${size.format(local.diskBytes / 1e9)} 空间。`} action="删除" pending={busy}
      close={() => setDeleting(false)} confirm={() => void models.changeLocalSpeech(api.deleteLocalSpeech).then(() => setDeleting(false))} />}
  </>;
}

/** One text role: what runs it, its model and its thinking level. Every choice is saved at once. */
function Role({ role, assignment, models, snapshot }: { role: TextModelRole; assignment: ModelAssignment; models: ServiceModels; snapshot: ServiceModelSettings }) {
  const { runtimes, saving } = models;
  const { parent, explicit, effective } = assignment;
  const external = isExternal(assignment);
  const disabled = models.busy || !assignment.editable;
  const [levels, setLevels] = useState<{ key: string; thinking: string[] }>();
  const runtime = runtimes.find(({ name, type }) => name === effective.runtime && type !== "builtin");
  const model = runtime?.models?.find(({ id }) => id === effective.modelId);
  const key = `${effective.runtime}/${effective.modelId}`;
  const unknown = external && model?.thinking === null;
  // Some runtimes publish the levels of their default model only.
  useEffect(() => {
    if (!unknown || !effective.runtime || !effective.modelId) return;
    const controller = new AbortController();
    api.serviceRuntimeModel(effective.runtime, effective.modelId, controller.signal)
      .then(({ thinking }) => setLevels({ key, thinking: thinking ?? [] }), () => undefined);
    return () => controller.abort();
  }, [effective.modelId, effective.runtime, key, unknown]);
  const thinking = model?.thinking ?? (levels?.key === key ? levels.thinking : []);
  const parentRow = snapshot.assignments.find(({ id }) => id === parent);

  const runner = (id: string, label: string, detail: string | undefined, selected: boolean, next?: ModelSelection) =>
    <Runner key={id} id={id} label={label} detail={detail} selected={selected} saving={saving === role} disabled={disabled}
      choose={next && (() => void models.assign(role, next))} />;

  return <>
    <Group title="运行方式" notes={[roleNotes[role]]}>
      {parent && runner("follow", `跟随${modelLabels[parent]}`, parentRow && runtimeName(parentRow.effective.runtime, runtimes), !explicit.runtime, {})}
      {runner("builtin", runtimeName("builtin", runtimes), "使用已添加的模型提供商", explicit.runtime === "builtin" || (!parent && !external), { runtime: "builtin" })}
      {runtimes.filter(({ type }) => type !== "builtin").map((item) => {
        const first = item.status === "ready" ? item.models?.[0] : undefined;
        return runner(item.name, runtimeName(item.name, runtimes), runtimeStatus(item), explicit.runtime === item.name,
          first && { runtime: item.name, modelId: first.id });
      })}
      <RuntimesPending models={models} />
    </Group>
    {external && explicit.runtime && <Group title="模型">
      <OptionRow label="模型" text={runtimeModelName(effective, runtimes) ?? "未配置"} value={effective.modelId ?? ""} disabled={disabled || runtime?.status !== "ready"}
        // Levels differ between models, so a new model starts from its default.
        choose={(modelId) => void models.assign(role, { runtime: effective.runtime, modelId })}>
        {!model && <option value={effective.modelId ?? ""}>{effective.modelId}（当前）</option>}
        {runtime?.models?.map(({ id, name }) => <option key={id} value={id}>{name}</option>)}
      </OptionRow>
      {thinking.length > 0 && <OptionRow label="思考强度" text={thinkingLabels[effective.thinking ?? "default"] ?? effective.thinking} value={effective.thinking ?? "default"} disabled={disabled}
        choose={(level) => void models.assign(role, { runtime: effective.runtime, modelId: effective.modelId, ...(level !== "default" && { thinking: level }) })}>
        {["default", ...thinking].map((level) => <option key={level} value={level}>{thinkingLabels[level] ?? level}</option>)}
      </OptionRow>}
    </Group>}
    {!external && <BuiltinModel assignment={assignment} models={models} snapshot={snapshot} disabled={disabled} />}
  </>;
}

function BuiltinModel({ assignment, models, snapshot, disabled }: { assignment: ModelAssignment; models: ServiceModels; snapshot: ServiceModelSettings; disabled: boolean }) {
  const { id: role, explicit, effective } = assignment;
  // Feed and organize have no default of their own; they use the background model.
  const own = snapshot.roles.find(({ id }) => id === role);
  if (!own && explicit.runtime !== "builtin") return null;
  const { choices, provider } = modelOptions({ id: own ? role : "background", providerId: effective.providerId ?? "" }, snapshot.providers, snapshot.accounts);
  const same = !own && !explicit.modelId;
  const value = effective.modelId ? JSON.stringify([effective.providerId, effective.modelId]) : "";
  const offered = provider?.models.some(({ id }) => id === effective.modelId);
  return <Group title="模型">
    <OptionRow label="模型" detail={provider?.name} text={effective.modelId || "未配置"} value={same ? "same" : value} disabled={disabled}
      choose={(next) => {
        if (next === "same") return void models.assign(role, { runtime: "builtin" });
        const [providerId, modelId] = JSON.parse(next) as [string, string];
        if (own && !explicit.modelId) void models.selectModel(own, providerId, modelId);
        else void models.assign(role, { runtime: "builtin", providerId, modelId });
      }}>
      {!own && <option value="same">与后台任务相同</option>}
      {!same && (!value ? <option value="" disabled>未配置</option> : !offered && <option value={value}>{effective.modelId}（当前）</option>)}
      <ProviderOptions choices={choices} />
    </OptionRow>
  </Group>;
}

function Runtimes({ models, snapshot }: { models: ServiceModels; snapshot: ServiceModelSettings }) {
  const { runtimes, runtimesState } = models;
  return <>
    {runtimes.filter(({ type }) => type !== "builtin").map((runtime) => {
      const roles = snapshot.assignments.filter(({ effective }) => effective.runtime === runtime.name).map(({ id }) => modelLabels[id]).join("、");
      return <Group key={runtime.name} title={runtimeName(runtime.name, runtimes)} notes={[runtimeGuidance(runtime)]}>
        <Row label="状态" detail={runtime.version ? `版本 ${runtime.version}` : undefined}>{runtimeStatus(runtime)}</Row>
        {runtimeQuota(runtime).map((quota) => <QuotaBar key={quota.id} quota={quota} />)}
        {roles && <Row label="正在用于"><span className="block truncate">{roles}</span></Row>}
      </Group>;
    })}
    <Button type="button" variant="secondary" className="min-h-12 w-full rounded-full bg-white text-[17px] font-semibold dark:bg-[#262626]"
      disabled={runtimesState === "reading"} onClick={() => void models.readRuntimes(true)}>
      {runtimesState === "reading" ? "正在检测…" : runtimesState === "failed" ? "检测失败，点按重试" : "重新检测"}
    </Button>
  </>;
}

function ProviderOptions({ choices }: { choices: ModelProvider[] }) {
  return choices.map((item) => <optgroup key={item.id} label={item.name + (item.available ? "" : "（不可用）")} disabled={!item.available}>
    {item.models.map(({ id }) => <option key={id} value={JSON.stringify([item.id, id])}>{id}</option>)}
  </optgroup>);
}

function RoleGroups({ models, snapshot, openRole }: { models: ServiceModels; snapshot: ServiceModelSettings; openRole: (role: PagedModelRole) => void }) {
  const providerNotes = (ids: ServiceModelRole[]) => snapshot.providers.filter((p) => ids.some((id) => p.roles.includes(id))).map((p) =>
    !p.available ? `${p.name}：${p.reason ?? "当前不可用"}` : p.error ? `${p.name}：无法读取模型列表（${p.error}）` : undefined);
  const texts = snapshot.assignments.filter(({ id }) => id !== "image");
  const image = snapshot.assignments.find(({ id }) => id === "image");
  const local = snapshot.localSpeech;
  return <>
    {texts.length > 0 && <Group title="对话和任务" notes={["未单独设置的岗位跟随上一级的运行方式。", ...providerNotes(textRoles)]}>
      {texts.map((item) => <LinkRow key={item.id} label={modelLabels[item.id]} data-model-role={item.id}
        detail={runtimeName(item.effective.runtime, models.runtimes) + (isExternal(item) && !item.explicit.runtime && item.parent ? `，跟随${modelLabels[item.parent]}` : "")}
        value={runtimeModelName(item.effective, models.runtimes) || "未配置"} onClick={() => openRole(item.id)} />)}
    </Group>}
    {roleGroups.map(({ title, roles: ids }) => {
      const roles = ids.flatMap((id) => snapshot.roles.find((role) => role.id === id) ?? []);
      if (!roles.length) return null;
      return <Group key={title} title={title} notes={providerNotes(ids)}>
        {roles.map((role) => role.id === "image" && image ? <LinkRow key="image" label={modelLabels.image} data-model-role="image"
          detail={isExternal(image) ? `${runtimeName(image.effective.runtime, models.runtimes)} 订阅` : modelOptions(role, snapshot.providers, snapshot.accounts).provider?.name}
          value={isExternal(image) ? "自动选择" : role.modelId || "未配置"} onClick={() => openRole("image")} />
          : role.id === "speech" && local ? <LinkRow key="speech" label={modelLabels.speech} data-model-role="speech"
          detail={local.selected ? "本机识别" : modelOptions(role, snapshot.providers, snapshot.accounts).provider?.name}
          value={local.selected && local.state !== "ready" ? localSpeechText(local) : role.modelId || "未配置"} onClick={() => openRole("speech")} />
          : <RoleRow key={role.id + "-" + snapshot.revision} role={role} providers={snapshot.providers} accounts={snapshot.accounts}
          busy={models.saving === role.id} disabled={models.busy} select={(provider, model) => void models.selectModel(role, provider, model)} />)}
      </Group>;
    })}
    <Group title="模型列表" notes={["更改后新会话生效。"]}>
      <button type="button" className={actionRow} disabled={models.loading || Boolean(models.saving)} onClick={() => void models.refresh(true)}>
        {models.loading ? "正在读取…" : "刷新模型列表"}
      </button>
    </Group>
  </>;
}

function RoleRow({ role, title, providers, accounts, busy, disabled, select }: {
  role: ServiceModel; title?: string; providers: ModelProvider[]; accounts?: ModelAccount[]; busy: boolean; disabled: boolean; select: (provider: string, model: string) => void;
}) {
  const { choices, provider } = modelOptions(role, providers, accounts);
  const label = title ?? modelLabels[role.id];
  const current = role.modelId ? JSON.stringify([role.providerId, role.modelId]) : "";
  const offered = choices.some((item) => item.id === role.providerId && item.models.some(({ id }) => id === role.modelId));
  const status = busy ? "正在保存…" : !role.available && role.modelId ? "不可用" : "";
  const detail = [provider?.name ?? role.providerId, status].filter(Boolean).join(" · ");
  return <div className="min-w-0">
    {role.editable ? <OptionRow id={"service-model-" + role.id} label={label} detail={detail} text={role.modelId || "未配置"} value={current}
      disabled={disabled || !choices.some((item) => item.available && item.models.length)}
      choose={(value) => { const [providerId, modelId] = JSON.parse(value) as [string, string]; select(providerId, modelId); }}>
      {!current ? <option value="" disabled>未配置</option> : !offered && <option value={current}>{role.modelId}（当前）</option>}
      <ProviderOptions choices={choices} />
    </OptionRow> : <Row label={label} detail={detail}>{role.modelId || "未配置"}</Row>}
    {role.reason && <p className={cn("pb-3 text-[13px]", muted)}>{role.reason}</p>}
  </div>;
}

const compact = new Intl.NumberFormat("zh-CN", { notation: "compact", maximumSignificantDigits: 4 });
const count = new Intl.NumberFormat("zh-CN");
const total = (value: { inputTokens: number; outputTokens: number }) => value.inputTokens + value.outputTokens;
const roleText = (account: ModelAccount) => account.roles.map((id) => modelLabels[id]).filter(Boolean).join("、");

function Accounts({ snapshot, busy, openAccount, add }: {
  snapshot: ServiceModelSettings; busy: boolean; openAccount: (account: ModelAccount) => void; add: () => void;
}) {
  const [usage, setUsage] = useState<ModelUsage>();
  useEffect(() => {
    const controller = new AbortController();
    // The list stays useful without the totals.
    api.modelUsage(7, controller.signal).then(setUsage, () => undefined);
    return () => controller.abort();
  }, [snapshot.revision]);
  return <Group title="内置" notes={["用量为近 7 天的文本 token，由 Sprout 统计。"]}>
    {snapshot.accounts?.map((account) => {
      const used = usage?.accounts.find(({ id }) => id === account.id);
      // Only what Sprout itself runs: a role run by an agent is listed under that agent.
      const roles = roleText({ ...account, roles: account.roles.filter((role) => !snapshot.assignments.some((item) => item.id === role && isExternal(item))) });
      return <LinkRow key={account.id} short label={account.name} data-model-account={account.id}
        detail={roles ? `用于${roles}` : account.editable ? "未使用" : account.reason ?? "未使用"}
        value={snapshot.providers.some((p) => !p.available && account.providerIds.includes(p.id)) ? "未设置密钥" : used && total(used) > 0 ? compact.format(total(used)) : undefined}
        onClick={() => openAccount(account)} />;
    })}
    <button type="button" className={actionRow} disabled={busy || !snapshot.vendors?.length} onClick={add}>添加提供商</button>
  </Group>;
}

function Account({ account, providers, models, close }: { account: ModelAccount; providers: ModelProvider[]; models: ServiceModels; close: () => void }) {
  const [key, setKey] = useState("");
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState<{ ok: boolean; text: string }>();
  const [deleting, setDeleting] = useState(false);
  const roles = roleText(account);

  async function saveKey(event: FormEvent) {
    event.preventDefault();
    const next = key.trim();
    if (!next || saving) return;
    setSaving(true);
    setNotice(undefined);
    try {
      const saved = await models.changeAccounts((revision, signal) => api.replaceModelAccountKey(account.id, revision, next, signal));
      setKey("");
      // The service merges accounts that now share a key; this page then has no account to show.
      if (saved.accountId !== account.id) return close();
      setNotice({ ok: true, text: saved.verified ? "密钥已保存并验证。" : "密钥已保存，暂时无法验证是否有效。" });
    } catch (failure) {
      setNotice({ ok: false, text: errorMessage(failure) });
    } finally {
      setSaving(false);
    }
  }

  async function remove() {
    setSaving(true);
    setNotice(undefined);
    try {
      await models.changeAccounts((revision, signal) => api.deleteModelAccount(account.id, revision, signal));
      close();
    } catch (failure) {
      setNotice({ ok: false, text: errorMessage(failure) });
      setDeleting(false);
    } finally {
      setSaving(false);
    }
  }

  return <>
    <Quota account={account} />
    <Usage account={account.id} />
    {account.editable && <>
      <form autoComplete="off" onSubmit={(event) => void saveKey(event)}>
        <Group title="密钥" notes={[account.providerIds.length > 1 ? `更换后，${account.providerIds.map((id) => providers.find((p) => p.id === id)?.name ?? id).join("、")}会一起使用新密钥。` : undefined]}>
          <Field label={account.hasKey ? "已保存" : "未设置"} aria-label="密钥" type="password" autoComplete="new-password" value={key} disabled={saving}
            placeholder={account.hasKey ? "输入新密钥可替换" : "输入密钥"} onChange={(event) => { setKey(event.target.value); setNotice(undefined); }} />
          {key && <button type="submit" className={actionRow} disabled={saving || models.busy}>{saving ? "正在验证密钥…" : "保存密钥"}</button>}
        </Group>
      </form>
      {notice && <p role={notice.ok ? "status" : "alert"} className={notice.ok ? footnote : problem}>{notice.text}</p>}
      <div className="flex flex-col gap-2">
        <div className="rounded-[21px] bg-white px-[18px] dark:bg-[#262626]">
          <button type="button" className={cn(actionRow, "text-[#c02038] dark:text-[#ff5a66]")} disabled={Boolean(roles) || saving || models.busy}
            onClick={() => setDeleting(true)}>删除提供商</button>
        </div>
        {roles && <p className={footnote}>先在「模型配置」中为{roles}改选其他提供商，再删除。</p>}
      </div>
    </>}
    {!account.editable && account.reason && <p className={footnote}>{account.reason}</p>}
    {deleting && <ConfirmSheet title={`删除${account.name}？`} message="Sprout 会移除保存的密钥和连接。再次使用时需要重新添加。" action="删除" pending={saving}
      close={() => setDeleting(false)} confirm={() => void remove()} />}
  </>;
}

function Quota({ account }: { account: ModelAccount }) {
  const [quota, setQuota] = useState<ModelQuota>();
  const [loading, setLoading] = useState(false);
  const load = useCallback(async (refresh: boolean, signal?: AbortSignal) => {
    setLoading(true);
    try {
      const next = await api.modelQuota(account.id, refresh, signal);
      if (!signal?.aborted) setQuota(next);
    } catch {
      if (!signal?.aborted) setQuota({ status: "failed", fetchedAt: "", windows: [] });
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, [account.id]);
  useEffect(() => {
    if (!account.quota) return;
    const controller = new AbortController();
    void load(false, controller.signal);
    return () => controller.abort();
  }, [account.quota, load]);

  if (!account.quota && !account.consoleUrl) return null;
  return <Group title="额度" notes={[account.quota ? undefined : "提供商未提供可读取额度的接口，请在控制台查看。"]}>
    {quota?.status === "ok" ? accountQuota(quota).map((window) => <QuotaBar key={window.id} quota={window} />) : quota && <p className={cn("py-3 text-[15px]", muted)}>{quota.reason ?? "暂时无法读取额度。"}</p>}
    {account.quota && <button type="button" className={actionRow} disabled={loading} onClick={() => void load(true)}>{loading ? "正在读取额度…" : "刷新额度"}</button>}
    {account.consoleUrl && <a href={account.consoleUrl} target="_blank" rel="noopener noreferrer" className={actionRow}>打开提供商控制台</a>}
  </Group>;
}

function Usage({ account }: { account: string }) {
  const [days, setDays] = useState<7 | 30>(7);
  const [usage, setUsage] = useState<ModelUsage>();
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setFailed(false);
    api.modelUsage(days, controller.signal).then(setUsage, () => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [days, attempt]);

  const shown = usage?.days === days ? usage : undefined;
  const used = shown?.accounts.find(({ id }) => id === account);
  const today = used?.daily.at(-1);
  return <Group title="用量" notes={["单位为 token，实际计费以提供商账单为准。"]}>
    <OptionRow label="统计范围" text={`近 ${days} 天`} value={String(days)} choose={(value) => setDays(value === "30" ? 30 : 7)}>
      <option value="7">近 7 天</option>
      <option value="30">近 30 天</option>
    </OptionRow>
    {used && used.calls > 0 ? <>
      <Row label="调用次数" detail={used.failed ? `其中失败 ${count.format(used.failed)} 次` : undefined}>{count.format(used.calls)}</Row>
      <Row label="输入" detail={used.cachedInputTokens ? `其中缓存 ${compact.format(used.cachedInputTokens)}` : undefined}>{compact.format(used.inputTokens)}</Row>
      <Row label="输出" detail={used.reasoningTokens ? `其中推理 ${compact.format(used.reasoningTokens)}` : undefined}>{compact.format(used.outputTokens)}</Row>
      {today && <Row label="今天">{compact.format(total(today))}</Row>}
      {used.models.length > 1 && used.models.map((model) => <Row key={model.id} label={model.id} detail={`调用 ${count.format(model.calls)} 次`}>{compact.format(total(model))}</Row>)}
    </> : shown ? <p className={cn("py-4 text-[15px]", muted)}>这段时间没有文本调用记录。</p>
      : failed ? <button type="button" className={actionRow} onClick={() => setAttempt((value) => value + 1)}>暂时无法读取用量，点按重试</button>
      : <Loading label="正在读取用量" />}
  </Group>;
}

function NewAccount({ snapshot, models, close }: { snapshot: ServiceModelSettings; models: ServiceModels; close: () => void }) {
  const vendors = snapshot.vendors ?? [];
  const [vendorId, setVendorId] = useState("");
  const [draft, setDraft] = useState({ apiKey: "", name: "", baseUrl: "", protocol: "chat_completions" as "chat_completions" | "responses", models: "" });
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState("");
  const vendor = vendors.find(({ id }) => id === vendorId) ?? vendors[0];
  if (!vendor) return <p className={footnote}>当前没有可添加的提供商。</p>;

  const complete = vendor.custom ? Boolean(draft.name.trim() && draft.baseUrl.trim()) : Boolean(draft.apiKey.trim());
  const field = (name: "apiKey" | "name" | "baseUrl" | "models") => ({
    value: draft[name], disabled: saving,
    onChange: (event: { target: { value: string } }) => { setDraft({ ...draft, [name]: event.target.value }); setFailure(""); },
  });

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!complete || saving) return;
    setSaving(true);
    setFailure("");
    const names = draft.models.split(/[,，\n]/).map((item) => item.trim()).filter(Boolean);
    try {
      await models.changeAccounts((revision, signal) => api.addModelAccount({
        revision, vendorId: vendor.id, apiKey: draft.apiKey.trim(),
        ...(vendor.custom && { name: draft.name.trim(), baseUrl: draft.baseUrl.trim(), protocol: draft.protocol, ...(names.length > 0 && { models: names }) }),
      }, signal));
      close();
    } catch (error) {
      setFailure(errorMessage(error));
      setSaving(false);
    }
  }

  return <form autoComplete="off" className="flex flex-col gap-4" onSubmit={(event) => void save(event)}>
    <Group title="提供商" notes={[vendor.custom ? "适用于提供 OpenAI 兼容接口的服务。模型名称可留空，由提供商的模型列表提供。" : undefined]}>
      <OptionRow label="提供商" text={vendor.name} value={vendor.id} disabled={saving} choose={(id) => { setVendorId(id); setFailure(""); }}>
        {vendors.map(({ id, name }) => <option key={id} value={id}>{name}</option>)}
      </OptionRow>
      {vendor.custom && <>
        <Field label="名称" placeholder="例如 DeepSeek" {...field("name")} />
        <Field label="服务地址" type="url" placeholder="https://api.example.com/v1" {...field("baseUrl")} />
        <OptionRow label="接口类型" text={draft.protocol === "responses" ? "Responses" : "Chat Completions"} value={draft.protocol} disabled={saving}
          choose={(value) => setDraft({ ...draft, protocol: value === "responses" ? "responses" : "chat_completions" })}>
          <option value="chat_completions">Chat Completions</option>
          <option value="responses">Responses</option>
        </OptionRow>
        <Field label="模型名称" placeholder="可选，多个用逗号分隔" {...field("models")} />
      </>}
      <Field label="密钥" type="password" autoComplete="new-password" placeholder={vendor.keyHint ?? "从提供商控制台复制"} {...field("apiKey")} />
    </Group>
    {failure && <p role="alert" className={problem}>{failure}</p>}
    <Button type="submit" className="self-start rounded-full px-6" disabled={!complete || saving || models.busy}>{saving ? "正在验证密钥…" : "添加"}</Button>
  </form>;
}
