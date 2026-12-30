import { Check, ChevronRight, ChevronsUpDown, CircleX } from "@/components/ui/icons";
import { DropdownMenu } from "radix-ui";
import { useCallback, useEffect, useId, useRef, useState } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, api, streamConnectorUpdates } from "@/client/api";
import type { ApprovalLevel, BrowserGrants, ConnectorPolicy, PermissionCategory, PermissionGroup, PermissionInventory, PermissionSnapshot, PublicSearchRule, PublicSearchScope, SiteRule, WebsitePolicy } from "@/client/api";
import { errorMessage } from "@/client/format";
import { notifySharedChange, refreshSharedState } from "@/client/live-transport";
import { Badge } from "@/components/ui/badge";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { Field, FieldLabel } from "@/components/ui/field";
import { cn } from "@/lib/utils";
import { permissionsChanged } from "@/features/approvals/approvals";
import { commandMode } from "@/features/approvals/exec";
import { term } from "@/lib/skin-theme";

export const permissionLabels: Record<PermissionCategory, string> = {
  connectors: "连接器",
  websites: "网站",
  get apps() { return term.app; },
  tasks: "定时任务",
  network: "直接网络协议",
  exec: "本机命令",
};

/** The website menu: 允许 / 询问 / 拒绝 with a check on the current rule, then a red 撤回 that removes it. */
const websiteRules: { mode: SiteRule; label: string }[] = [{ mode: "allow", label: "允许" }, { mode: "ask", label: "询问" }, { mode: "deny", label: "拒绝" }];
const publicSearchRuleLabels: Record<PublicSearchRule, string> = {
  default: "继承发布授权",
  allow: "允许已通过审批的公开检索",
  deny: "禁止公开检索",
};
const connectorPermissionsUnavailable = "connector_permissions_unavailable";
const connectorPermissionsReadFailure = "暂时无法读取连接器权限。";

function isConnectorPermissionFailure(error: unknown) {
  return error instanceof APIError && error.code === connectorPermissionsUnavailable;
}

function availability(group: PermissionGroup) {
  if (group.category === "connectors" && group.reason === connectorPermissionsUnavailable) return "暂不可用";
  if (!group.available) return "不可用";
  return group.editable ? "可编辑" : "只读";
}

function Counts({ group, id }: { group: PermissionGroup; id?: string }) {
  return <span id={id} className="text-xs text-stone-600 dark:text-[#adadad]">
    {group.category === "connectors" && group.reason === connectorPermissionsUnavailable
      ? "权限计数暂不可用" : `${group.itemCount} 项 · ${group.permissionCount} 项权限`}
  </span>;
}

/** An empty category is one grey line under the title. */
const emptyTitles: Record<PermissionCategory, string> = {
  connectors: "暂无连接器",
  websites: "尚无审核规则。",
  get apps() { return `暂无${term.app}`; },
  tasks: "暂无定时任务",
  network: "暂无记录",
  exec: "暂无可用命令",
};

const approvalLevels: [ApprovalLevel, string, string][] = [
  ["ask", "每次询问", "白名单命令和已允许的操作直接执行，其余先问你"],
  ["auto", "替我审批", "由模型判断是否符合你的要求，拿不准再问你"],
  ["full", "完全放行", "不审查也不询问，付款、密码和账号变更仍需确认"],
];
/** Each default is a two-row choice with a checkmark. */
const connectorDefaults: [ConnectorPolicy, string, string][] = [
  ["ask_sensitive", "重要操作先问我", "写入内容和读取部分信息前确认"],
  ["ask_always", "始终询问", "每个操作都先确认"],
];
const websiteDefaults: [WebsitePolicy, string, string][] = [
  ["ask_unfamiliar_or_sharing", "有风险时先问我", "打开陌生网站，或可能透露你的信息时确认"],
  ["ask_always", "始终询问", "打开每个网站都先确认"],
];

const card = "overflow-hidden rounded-[21px] bg-white px-4 dark:bg-[#262626]";
const row = "flex min-h-14 w-full items-center gap-3 border-b border-black/8 py-2 text-start last:border-0 disabled:opacity-60 focus-visible:rounded-lg focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-sky-700 dark:border-white/12 dark:focus-visible:outline-sky-400";
const heading = "mb-2 px-1 text-[13px] text-stone-600 dark:text-[#adadad]";

function Choice<T extends string>({ label, options, value, disabled, select }: {
  label: string;
  options: [T, string, string][];
  value: T | undefined;
  disabled: boolean;
  select: (value: T) => void;
}) {
  const id = useId();
  return <section aria-labelledby={id}>
    <h2 id={id} className={heading}>{label}</h2>
    <div role="radiogroup" aria-labelledby={id} className={card}>
      {options.map(([option, title, detail]) => (
        <button key={option} type="button" role="radio" aria-checked={value === option} disabled={disabled}
          data-permission-default={option} onClick={() => { if (value !== option) select(option); }} className={row}>
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="text-[17px]">{title}</span>
            <span className="text-[13px] text-stone-600 dark:text-[#adadad]">{detail}</span>
          </span>
          {value === option && <Check aria-hidden="true" className="size-5 shrink-0" strokeWidth={2} />}
        </button>
      ))}
    </div>
  </section>;
}

const selectClass = "min-h-11 w-full rounded-lg border border-stone-300 bg-white px-2.5 py-1.5 text-sm outline-none focus-visible:ring-2 focus-visible:ring-sky-700 disabled:opacity-60 dark:border-[#484848] dark:bg-[#262626] dark:text-[#f4f4f4] dark:focus-visible:ring-sky-400";
const section = "rounded-[21px] bg-white p-4 dark:bg-[#262626]";

function publicSearchScope(category: PermissionCategory, entry: PermissionInventory["entries"][number]): PublicSearchScope | undefined {
  if (entry.publicSearch !== true) return;
  if (category === "apps") return { category, id: entry.id };
  if (category === "tasks" && typeof entry.appId === "string" && entry.appId) {
    return { category, id: entry.id, appId: entry.appId };
  }
}

export function PermissionSettings({ category, openCategory, openConnector, connectorUpdates, sessionID }: {
  category?: PermissionCategory;
  /** The open chat; its running task's browser grants are listed on the websites page. */
  sessionID?: string;
  openCategory: (category: PermissionCategory) => void;
  openConnector: (id: string) => void;
  connectorUpdates: boolean;
}) {
  const fields = useId();
  const controller = useRef<AbortController>(null);
  const activeLoad = useRef<(() => Promise<void>) | null>(null);
  const saving = useRef(false);
  const [snapshot, setSnapshot] = useState<PermissionSnapshot>();
  const [inventory, setInventory] = useState<PermissionInventory>();
  const [loadError, setLoadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [reset, setReset] = useState(false);
  const [confirmFull, setConfirmFull] = useState(false);
  const current = inventory?.category === category ? inventory : undefined;

  const load = useCallback(async () => {
    controller.current?.abort();
    const request = new AbortController();
    controller.current = request;
    try {
      if (category) {
        const group = await api.permissionInventory(category, request.signal);
        if (group?.category !== category || !Array.isArray(group.entries)) throw new Error("权限清单读取失败。");
        if (!request.signal.aborted) setInventory(group);
      } else {
        const top = await api.permissions(request.signal);
        if (!request.signal.aborted) setSnapshot(top);
      }
      if (!request.signal.aborted) setLoadError("");
    } catch (failure) {
      if (!request.signal.aborted) {
        setLoadError(isConnectorPermissionFailure(failure) ? connectorPermissionsReadFailure : errorMessage(failure));
      }
    }
  }, [category]);

  useEffect(() => {
    activeLoad.current = load;
    setActionError("");
    setNotice("");
    void load();
    const stop = refreshSharedState("permissions", () => { void load(); }, { poll: category !== "connectors" });
    return () => {
      activeLoad.current = null;
      stop();
      controller.current?.abort();
    };
  }, [category, load]);

  useEffect(() => {
    if (!connectorUpdates || (category && category !== "connectors")) return;
    let stop: (() => void) | undefined;
    function watchVisible() {
      if (document.visibilityState === "visible") {
        stop ??= streamConnectorUpdates(() => { void load(); });
      } else {
        stop?.();
        stop = undefined;
      }
    }
    watchVisible();
    document.addEventListener("visibilitychange", watchVisible);
    return () => {
      document.removeEventListener("visibilitychange", watchVisible);
      stop?.();
    };
  }, [category, connectorUpdates, load]);

  async function write(action: () => Promise<void>, success: string) {
    if (saving.current || loadError) return;
    saving.current = true;
    setBusy(true);
    setActionError("");
    setNotice("");
    try {
      await action();
      if (activeLoad.current === load) setNotice(success);
      notifySharedChange("permissions");
    } catch (failure) {
      if (activeLoad.current === load) {
        setActionError(failure instanceof APIError && failure.status === 409
          ? "权限设置已变化，已重新读取。请核对后再修改。"
          : errorMessage(failure));
      }
    } finally {
      if (activeLoad.current) {
        setReset(false);
        setConfirmFull(false);
        await activeLoad.current();
        setBusy(false);
      }
      saving.current = false;
    }
  }

  const ready = category ? current : snapshot;
  return <div className="flex flex-col gap-4">
    {loadError && <div className="flex items-start gap-3"><Failure message={loadError} />
      <Button type="button" variant="secondary" onClick={() => void load()}>重试</Button></div>}
    {actionError && <Failure message={actionError} />}
    {notice && <p role="status" className="text-sm text-stone-600 dark:text-[#adadad]">{notice}</p>}
    {!ready ? !loadError && <Loading page /> : category && current ? current.entries.length === 0 && current.available ? (
      <p data-permission-empty className="px-1 pt-1 text-start text-[17px] text-stone-600 dark:text-[#adadad]">{emptyTitles[current.category]}</p>
    ) : (
      <section className={section}>
        <div className="flex items-center justify-between gap-2">
          <Counts group={current} /><Badge variant="secondary">{availability(current)}</Badge>
        </div>
        {!current.available ? (
          current.category === "connectors" && current.reason === connectorPermissionsUnavailable ? (
            <div className="mt-3 flex items-start gap-3">
              <Failure message={connectorPermissionsReadFailure} />
              <Button type="button" variant="secondary" onClick={() => void load()}>重试</Button>
            </div>
          ) : <p className="mt-3 text-sm text-stone-600 dark:text-[#adadad]">当前实例没有注册此类别的执行器。</p>
        )
          : <>
            {current.category === "websites" && sessionID && <BrowserGrantsSection sessionID={sessionID} />}
            {!current.editable && <p className="mt-3 text-sm text-stone-600 dark:text-[#adadad]">此类别仅供查看。</p>}
            {current.category === "tasks" && current.editable && current.entries.some((entry) => publicSearchScope("tasks", entry)) &&
              <p className="mt-3 text-sm text-stone-600 dark:text-[#adadad]">所属{term.app}禁止公开检索时，排期也不能检索。</p>}
            {current.entries.length === 0 ? <p className="mt-3 text-sm text-stone-600 dark:text-[#adadad]">暂无记录。</p> : (
              <ul className="mt-2 divide-y divide-black/8 dark:divide-white/12" aria-label={permissionLabels[current.category]}>
                {current.entries.map((entry) => {
                  if (current.category === "exec") return <li key={entry.id} className="pt-3">
                    <Choice<"ask" | "deny"> label="本机命令" value={commandMode(entry.mode)}
                      disabled={busy || !current.editable || Boolean(loadError)}
                      options={[
                        ["ask", "允许执行", "仅限前台聊天和通话，按审批等级处理"],
                        ["deny", "禁止执行", "撤销待处理的申请并停止正在运行的命令"],
                      ]}
                      select={(mode) => void write(() => api.changeExecRule(current.revision, mode),
                        mode === "deny" ? "已禁止执行本机命令。" : "已允许执行本机命令。")} />
                  </li>;
                  if (current.category === "connectors") return <li key={entry.id} className="min-w-0">
                    <Button type="button" variant="ghost" disabled={Boolean(loadError)} data-permission-connector-id={entry.id}
                      className="h-auto min-h-14 w-full justify-between whitespace-normal text-start"
                      onClick={() => openConnector(entry.id)}>
                      <span className="min-w-0 wrap-anywhere">{entry.title}</span>
                      <ChevronRight aria-hidden="true" data-icon="inline-end" />
                    </Button>
                  </li>;
                  const rowKey = current.category === "tasks" && entry.appId
                    ? JSON.stringify([entry.appId, entry.id]) : entry.id;
                  const searchFieldID = `${fields}-public-search-${encodeURIComponent(rowKey)}`;
                  const searchScope = current.editable ? publicSearchScope(current.category, entry) : undefined;
                  return <li key={rowKey} className="min-w-0 py-3">
                    <div className="flex min-w-0 items-center justify-between gap-3">
                      <p className="text-sm font-medium wrap-anywhere">{entry.title}</p>
                      {current.category === "websites" && current.editable && <WebsiteRuleMenu title={entry.title} mode={entry.mode || "default"}
                        disabled={busy || Boolean(loadError)}
                        change={(mode) => void write(() => api.changeWebsiteRule(entry.id, current.revision, mode),
                          mode === "default" ? "已撤回网站权限。" : "网站权限已保存。")} />}
                    </div>
                    {searchScope && <Field className="mt-2">
                      <FieldLabel htmlFor={searchFieldID}>公开检索<span className="sr-only"> {entry.title}</span></FieldLabel>
                      <select id={searchFieldID} className={selectClass} disabled={busy || Boolean(loadError)}
                        value={entry.mode === "allow" || entry.mode === "deny" ? entry.mode : "default"}
                        onChange={(event) => {
                          const mode = event.currentTarget.value as PublicSearchRule;
                          void write(() => api.changePublicSearchRule(searchScope, current.revision, mode), "公开检索权限已保存。");
                        }}>
                        {Object.entries(publicSearchRuleLabels).map(([mode, label]) => <option key={mode} value={mode}>{label}</option>)}
                      </select>
                    </Field>}
                  </li>;
                })}
              </ul>
            )}
          </>}
      </section>
    ) : snapshot && <>
      <Choice label="审批等级" options={approvalLevels} value={snapshot.defaults.level}
        disabled={busy || Boolean(loadError)}
        select={(level) => {
          if (level === "full") setConfirmFull(true);
          else void write(() => api.changePermissionDefaults(snapshot.revision, { level }), "");
        }} />
      {snapshot.defaults.level !== "ask" &&
        <p className="-mt-2 px-1 text-[13px] text-stone-600 dark:text-[#adadad]">连接器和网站的单独设置仅在“每次询问”和后台任务中生效。</p>}
      <Choice label="连接器默认规则" options={connectorDefaults} value={snapshot.defaults.connectors}
        disabled={busy || Boolean(loadError)}
        select={(connectors) => void write(() => api.changePermissionDefaults(snapshot.revision, { connectors }), "")} />
      <Choice label="网站访问默认规则" options={websiteDefaults} value={snapshot.defaults.websites}
        disabled={busy || Boolean(loadError)}
        select={(websites) => void write(() => api.changePermissionDefaults(snapshot.revision, { websites }), "")} />
      <nav aria-labelledby={fields + "-manage"}>
        <h2 id={fields + "-manage"} className={heading}>管理权限</h2>
        <ul className={card}>
          {snapshot.groups.map((group) => {
            if (!(group.category in permissionLabels)) return null;
            const summaryID = fields + "-count-" + group.category;
            const unavailable = group.category === "connectors" && group.reason === connectorPermissionsUnavailable;
            return <li key={group.category} className="border-b border-black/8 last:border-0 dark:border-white/12">
              <button type="button" aria-label={permissionLabels[group.category]} aria-describedby={summaryID}
                data-permission-category={group.category} onClick={() => openCategory(group.category)}
                className={cn(row, "border-0")}>
                <span className="min-w-0 flex-1 text-[17px] wrap-anywhere">{permissionLabels[group.category]}</span>
                <span id={summaryID} className="text-[17px] text-stone-600 dark:text-[#adadad]">
                  {unavailable ? "暂不可用" : group.itemCount}
                </span>
                <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-stone-500 dark:text-[#adadad] rtl:rotate-180" strokeWidth={1.65} />
              </button>
            </li>;
          })}
        </ul>
      </nav>
      <div className={card}>
        <button type="button" disabled={busy || Boolean(loadError)} onClick={() => setReset(true)}
          className={cn(row, "text-[17px] text-red-600 dark:text-red-400")}>
          恢复默认权限
        </button>
      </div>
      {confirmFull && <ConfirmSheet title="完全放行？" message="助理在聊天和通话中执行命令、操作网站和连接器时，不再审查，也不再询问你。单独设为禁止或询问的连接器和网站也会放行。" action="完全放行" pending={busy}
        close={() => setConfirmFull(false)} confirm={() => void write(() => api.changePermissionDefaults(snapshot.revision, { level: "full" }), "")} />}
      {reset && <ConfirmSheet title="重置权限？" message="将恢复上方三项默认设置，清除网站和公开检索覆盖，并撤销尚未使用的审批结果。连接器的操作规则和历史记录会保留。" action="重置权限" pending={busy}
        close={() => setReset(false)} confirm={() => void write(() => api.resetPermissions(snapshot.revision), "已恢复默认权限。")} />}
    </>}
  </div>;
}


/** Browser access granted for this chat's running task. Read from the service each time; revoking never retries. */
function BrowserGrantsSection({ sessionID }: { sessionID: string }) {
  const [data, setData] = useState<{ sessionID: string; grants: BrowserGrants }>();
  const [working, setWorking] = useState("");
  const [notice, setNotice] = useState("");
  const read = useCallback(async (signal?: AbortSignal) => {
    try {
      const grants = await api.browserGrants(sessionID, signal);
      if (!signal?.aborted) setData({ sessionID, grants });
    } catch { /* Keep the last list; the next change or visit reads again. */ }
  }, [sessionID]);
  useEffect(() => {
    const controller = new AbortController();
    void read(controller.signal);
    const again = () => void read();
    window.addEventListener(permissionsChanged, again);
    return () => { controller.abort(); window.removeEventListener(permissionsChanged, again); };
  }, [read]);
  const grants = data?.sessionID === sessionID ? data.grants : undefined;
  if (!grants?.grants.length && !notice) return null;
  async function revoke(id: string) {
    if (working || !grants) return;
    setWorking(id);
    try {
      await api.revokeBrowserGrant(id, sessionID, grants.revision);
      setNotice("");
    } catch (failure) {
      const status = failure instanceof APIError ? failure.status : undefined;
      setNotice(status === 409 ? "授权已变化，已读取最新状态。" : status === 404 ? "" : "未能撤回，请重试。");
    } finally {
      await read();
      setWorking("");
    }
  }
  return <section aria-label="此任务" className="mt-3 rounded-2xl bg-white p-3 dark:bg-[#262626]">
    <h3 className="text-sm font-semibold">此任务</h3>
    <ul className="mt-1 divide-y divide-black/8 dark:divide-white/12">
      {grants?.grants.map((grant) => {
        let site = grant.origin;
        try { site = new URL(grant.origin).host || grant.origin; } catch { /* "*" for all sites. */ }
        return <li key={grant.id} className="flex min-w-0 items-center justify-between gap-3 py-2.5">
          <span className="min-w-0">
            <span className="block text-sm wrap-anywhere">{grant.scope === "task_web" ? "所有网站" : site}</span>
            <span className="block text-xs text-stone-600 dark:text-[#adadad]">{grant.scope === "task_web" ? "本次任务内允许所有网站" : "本次任务内允许"}</span>
          </span>
          <Button type="button" size="sm" variant="outline" className="text-red-700 dark:text-red-300" disabled={Boolean(working)}
            onClick={() => void revoke(grant.id)}>撤回</Button>
        </li>;
      })}
    </ul>
    {notice && <p className="mt-1 text-xs text-stone-600 dark:text-[#adadad]">{notice}</p>}
  </section>;
}

function WebsiteRuleMenu({ title, mode, disabled, change }: { title: string; mode: SiteRule; disabled: boolean; change: (mode: SiteRule) => void }) {
  const item = "relative flex h-11 cursor-default items-center rounded-2xl ps-10 pe-4 outline-none data-highlighted:bg-[#eeeef0] data-disabled:opacity-40 dark:data-highlighted:bg-[#2c2c2e]";
  return <DropdownMenu.Root modal={false}>
    <DropdownMenu.Trigger asChild disabled={disabled}>
      <button type="button" aria-label={`网站权限 ${title}`}
        className="flex shrink-0 items-center gap-1 text-[15px] text-stone-600 disabled:opacity-50 dark:text-[#adadad]">
        {websiteRules.find((rule) => rule.mode === mode)?.label ?? "默认"}
        <ChevronsUpDown aria-hidden="true" className="size-4" />
      </button>
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={6} collisionPadding={16}
        className="sprout-menu z-40 min-w-56 rounded-[26px] border border-black/8 bg-white/95 p-2 text-[17px] shadow-lg backdrop-blur-lg dark:border-white/12 dark:bg-[#262626]/95">
        <DropdownMenu.RadioGroup value={mode} onValueChange={(value) => { if (value !== mode) change(value as SiteRule); }}>
          {websiteRules.map((rule) => <DropdownMenu.RadioItem key={rule.mode} value={rule.mode} className={item}>
            <DropdownMenu.ItemIndicator className="absolute start-3.5"><Check aria-hidden="true" className="size-4" /></DropdownMenu.ItemIndicator>
            {rule.label}
          </DropdownMenu.RadioItem>)}
        </DropdownMenu.RadioGroup>
        <DropdownMenu.Separator className="mx-3 my-1.5 h-px bg-black/10 dark:bg-white/15" />
        <DropdownMenu.Item disabled={mode === "default"} onSelect={() => change("default")} className={cn(item, "text-red-600 dark:text-red-400")}>
          <CircleX aria-hidden="true" className="absolute start-3 size-[18px]" strokeWidth={1.7} /> 撤回
        </DropdownMenu.Item>
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}
