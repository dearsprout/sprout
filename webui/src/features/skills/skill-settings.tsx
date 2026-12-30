import { Switch } from "radix-ui";
import { useEffect, useId, useRef, useState, useSyncExternalStore } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api, APIError, observeConversationEvents } from "@/client/api";
import type { Skill, SkillCapability } from "@/client/api";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { useServiceConnection } from "@/features/connection/use-service-connection";

type ServiceStatus = ReturnType<typeof useServiceConnection>["status"];

type SkillPolicy = Skill & {
  id: string;
  installed: boolean;
  enabled: boolean;
  editable: boolean;
  available: boolean;
  version: string;
  scope: "instance";
  revision: number;
  requiredCapabilities: SkillCapability[];
};

type Change = { enabled: boolean } | { capabilityID: string; granted: boolean };

const unavailableReasons: Record<string, string> = {
  disabled: "技能已停用。",
  missing_grants: "请授予所需权限后使用。",
  load_failed: "技能加载失败，暂不可修改。",
  source_conflict: "多个来源提供了同名技能，暂不可修改。",
  unsupported_requirement: "技能依赖当前服务不支持的运行条件，暂不可修改。",
  unsupported_descriptor: "技能描述文件格式不受支持，暂不可修改。",
  host_unverified: "技能的运行宿主尚未验证，暂不可修改。",
  unsupported_amends: "技能的扩展声明不受支持，暂不可修改。",
};
// Load or source failures stay read-only even if a response claims otherwise.
const failureReasons = new Set(["load_failed", "source_conflict", "unsupported_requirement",
  "unsupported_descriptor", "host_unverified", "unsupported_amends"]);

function unavailableReason(reason: string) {
  return Object.hasOwn(unavailableReasons, reason) ? unavailableReasons[reason] : "技能当前不可用。";
}

function canEdit(skill: SkillPolicy) {
  return skill.installed && skill.editable && !(skill.reason && failureReasons.has(skill.reason));
}

function describeChange(skill: SkillPolicy, change: Change) {
  if ("enabled" in change) return change.enabled ? "启用技能" : "停用技能";
  const capability = skill.requiredCapabilities.find((item) => item.id === change.capabilityID);
  return `${change.granted ? "授予" : "撤销"}“${capability?.name ?? change.capabilityID}”`;
}
type SaveFailure = { skillName: string; message: string };

type Snapshot = {
  items: Skill[];
  readState: "loading" | "ready" | "failed";
  readError: string;
  pending: ReadonlySet<string>;
  failures: ReadonlyMap<string, SaveFailure>;
};

// The desktop shortcut and settings can both be open. They share confirmed values and pending writes.
let snapshot: Snapshot = {
  items: [],
  readState: "loading",
  readError: "",
  pending: new Set(),
  failures: new Map(),
};

const listeners = new Set<() => void>();
const streamSubscriptions = new Map<string, { viewers: number; stop: () => void }>();
let catalogRequest: AbortController | undefined;
let refreshAfterWrites = false;

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

function getSnapshot() {
  return snapshot;
}

function update(next: Partial<Snapshot>) {
  snapshot = { ...snapshot, ...next };
  for (const listener of listeners) listener();
}

function hasPolicy(skill: Skill): skill is SkillPolicy {
  return Boolean(skill.id && skill.version)
    && typeof skill.installed === "boolean"
    && typeof skill.enabled === "boolean"
    && typeof skill.editable === "boolean"
    && typeof skill.available === "boolean"
    && skill.scope === "instance"
    && typeof skill.revision === "number" && Number.isSafeInteger(skill.revision) && skill.revision >= 0
    && Array.isArray(skill.requiredCapabilities);
}

async function loadSkills(restart = false) {
  // A read sent during a save could return before the write commits.
  if (snapshot.pending.size > 0) {
    refreshAfterWrites = true;
    update({ readState: "loading", readError: "" });
    return;
  }
  if (catalogRequest && !restart) return;
  catalogRequest?.abort();
  const request = new AbortController();
  catalogRequest = request;
  update({ readState: "loading", readError: "" });
  try {
    const items = await api.skills(request.signal);
    if (!Array.isArray(items)) throw new Error("Invalid skills catalog");
    if (!request.signal.aborted) update({ items, readState: "ready" });
  } catch (error) {
    if (request.signal.aborted) return;
    const readError = "技能目录读取失败。";
    update({ readState: "failed", readError });
  } finally {
    if (catalogRequest === request) catalogRequest = undefined;
  }
}

function watchSkillReconnect(sessionID: string) {
  let disconnected = false;
  const subscription = streamSubscriptions.get(sessionID) ?? {
    viewers: 0,
    stop: observeConversationEvents(sessionID, () => {}, (connected) => {
      if (!connected) {
        disconnected = true;
      } else if (disconnected) {
        disconnected = false;
        void loadSkills(true);
      }
    }),
  };
  subscription.viewers += 1;
  streamSubscriptions.set(sessionID, subscription);
  return () => {
    subscription.viewers -= 1;
    if (subscription.viewers === 0) {
      subscription.stop();
      streamSubscriptions.delete(sessionID);
    }
  };
}

async function saveSkill(confirmed: SkillPolicy, change: Change) {
  // Bind each action to the version and revision the control displayed.
  const { id, version, revision } = confirmed;
  const current = snapshot.items.find((skill) => skill.id === id);
  if (!current || !hasPolicy(current) || !canEdit(current)
    || current.version !== version || current.revision !== revision
    || snapshot.readState !== "ready" || snapshot.pending.has(id)) return;

  const failures = new Map(snapshot.failures);
  failures.delete(id);
  update({ pending: new Set(snapshot.pending).add(id), failures });
  try {
    const saved = "enabled" in change
      ? await api.setSkillEnablement(id, change.enabled, revision)
      : await api.setSkillGrant(id, change.capabilityID, change.granted, version, revision);
    if (!saved || !hasPolicy(saved) || saved.id !== id) throw new Error("Invalid saved skill policy");
    update({ items: snapshot.items.map((skill) => skill.id === id ? saved : skill) });
  } catch (error) {
    let message = "技能设置保存失败，请重试。";
    if (error instanceof APIError && (error.status === 409 || error.status === 404)) {
      refreshAfterWrites = true;
      // Keep the unsaved intent visible; the user decides whether to retry.
      message = error.status === 409
        ? `技能状态已变化，“${describeChange(current, change)}”未保存。请核对重新读取的状态后再修改。`
        : "技能或权限已不存在。请核对重新读取的列表。";
      update({ readState: "loading", readError: "" });
    }
    update({ failures: new Map(snapshot.failures).set(id, { skillName: current.name, message }) });
  } finally {
    const pending = new Set(snapshot.pending);
    pending.delete(id);
    update({ pending });
    if (refreshAfterWrites && pending.size === 0) {
      refreshAfterWrites = false;
      void loadSkills();
    }
  }
}

export default function SkillSettings({ serviceStatus, sessionID, showTitle = false }: {
  serviceStatus: ServiceStatus;
  sessionID?: string;
  showTitle?: boolean;
}) {
  const { items, readState, readError, pending, failures } = useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
  const [filter, setFilter] = useState("");
  const formerStatus = useRef(serviceStatus);

  useEffect(() => {
    const reload = () => { void loadSkills(); };
    const reconnect = () => { void loadSkills(true); };
    const visible = () => {
      if (document.visibilityState === "visible") reload();
    };
    reload();
    window.addEventListener("online", reconnect);
    document.addEventListener("visibilitychange", visible);
    return () => {
      window.removeEventListener("online", reconnect);
      document.removeEventListener("visibilitychange", visible);
    };
  }, []);

  useEffect(() => {
    if (sessionID) return watchSkillReconnect(sessionID);
  }, [sessionID]);

  useEffect(() => {
    const last = formerStatus.current;
    formerStatus.current = serviceStatus;
    if (serviceStatus === "ready" && (last === "unconnected" || last === "disconnected")) {
      void loadSkills(true);
    }
  }, [serviceStatus]);

  const query = filter.trim().toLowerCase();
  const visible = items.filter((skill) => `${skill.name} ${skill.description ?? ""}`.toLowerCase().includes(query));

  return (
    <section aria-label="技能设置" className="flex min-w-0 flex-col gap-4 px-4 pt-2 pb-6">
      {showTitle && <h2 className="text-base font-medium">技能</h2>}
      <Input value={filter} type="search" aria-label="搜索技能" placeholder="按名称或描述搜索"
        onChange={(event) => setFilter(event.target.value)} className="max-w-lg" />
      {readError && (
        <div className="flex flex-col items-start gap-2">
          <Failure message={readError} />
          <Button type="button" variant="secondary" size="sm" onClick={() => { void loadSkills(); }}>重试</Button>
        </div>
      )}
      {readState === "loading" && <Loading page />}
      {Array.from(failures, ([id, failure]) => !visible.some((skill) => skill.id === id) &&
        <Failure key={id} message={`${failure.skillName}：${failure.message}`} />)}
      {visible.length > 0 ? (
        <ul className="flex min-w-0 flex-col">
          {visible.map((skill) => (
            <SkillRow key={skill.id ?? skill.path ?? skill.name} skill={skill}
              pending={skill.id !== undefined && pending.has(skill.id)} refreshing={readState !== "ready"}
              failure={skill.id ? failures.get(skill.id)?.message : undefined} />
          ))}
        </ul>
      ) : readState === "ready" && (
        <p className="text-sm text-stone-600 dark:text-[#adadad]">{query ? "未找到匹配的技能。" : "当前没有已加载的技能。"}</p>
      )}
    </section>
  );
}

function SkillRow({ skill, pending, refreshing, failure }: { skill: Skill; pending: boolean; refreshing: boolean; failure?: string }) {
  const policy = hasPolicy(skill) ? skill : undefined;
  const editable = policy !== undefined && canEdit(policy);
  const disabled = pending || refreshing;
  return (
    <li className="flex min-w-0 flex-col gap-3 border-b border-stone-200 dark:border-[#484848] py-3 first:pt-0 last:border-0 last:pb-0">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
        <h3 className="min-w-0 wrap-anywhere text-sm font-semibold">{skill.name}</h3>
        {editable && (
          <Switch.Root checked={policy.enabled} disabled={disabled} aria-label={`${skill.name} 启用`}
            onCheckedChange={(enabled) => { void saveSkill(policy, { enabled }); }}
            className="group grid h-11 w-12 shrink-0 place-items-center rounded-full focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400 disabled:cursor-not-allowed disabled:opacity-50">
            <span className="flex h-6 w-11 items-center rounded-full bg-stone-500 group-data-[state=checked]:bg-[#111112] dark:bg-[#adadad] dark:group-data-[state=checked]:bg-[#f4f4f4]">
              <Switch.Thumb className="block size-4 translate-x-1 rounded-full bg-white dark:bg-[#262626] shadow-sm motion-safe:transition-transform data-[state=checked]:translate-x-6 rtl:-translate-x-1 rtl:data-[state=checked]:-translate-x-6" />
            </span>
          </Switch.Root>
        )}
      </div>
      {skill.description && <p className="wrap-anywhere text-sm text-stone-600 dark:text-[#adadad]">{skill.description}</p>}
      <div className="flex flex-wrap gap-1.5">
        {policy && <Badge variant="outline">{policy.enabled ? "已启用" : "已停用"}</Badge>}
        {typeof skill.available === "boolean" && <Badge variant={skill.available ? "secondary" : "outline"}>{skill.available ? "可用" : "不可用"}</Badge>}
      </div>
      {policy ? (
        <>
          {!policy.available && policy.reason && (
            <p className="text-sm text-stone-600 dark:text-[#adadad]">{unavailableReason(policy.reason)}</p>
          )}
          {policy.requiredCapabilities.length === 0 ? (
            <p className="text-sm text-stone-600 dark:text-[#adadad]">{policy.reason && failureReasons.has(policy.reason) ? "技能恢复可用后再核对所需权限。" : "此技能无需附加权限。"}</p>
          ) : (
            <div className="flex flex-col gap-2 rounded-lg border border-stone-200 dark:border-[#484848] p-3">
              <h4 className="text-sm font-medium">所需权限</h4>
              <p className="text-xs text-stone-600 dark:text-[#adadad]">授权适用于此实例的当前技能版本。</p>
              <ul className="flex flex-col gap-2">
                {policy.requiredCapabilities.map((capability) => (
                  <CapabilityRow key={capability.id} capability={capability} editable={Boolean(editable)} disabled={disabled}
                    change={(granted) => { void saveSkill(policy, { capabilityID: capability.id, granted }); }} />
                ))}
              </ul>
            </div>
          )}
        </>
      ) : (
        <p className="text-sm text-stone-600 dark:text-[#adadad]">当前服务仅提供此技能的目录信息。</p>
      )}
      {pending && <p role="status" className="text-sm text-stone-600 dark:text-[#adadad]">正在保存</p>}
      {failure && <Failure message={failure} />}
    </li>
  );
}

function CapabilityRow({ capability, editable, disabled, change }: {
  capability: SkillCapability;
  editable: boolean;
  disabled: boolean;
  change: (granted: boolean) => void;
}) {
  const granted = capability.status === "granted";
  const nameID = useId();
  return (
    <li className="flex min-w-0 flex-wrap items-start justify-between gap-2 border-t border-stone-200 dark:border-[#484848] pt-2">
      <div className="flex min-w-0 flex-1 flex-col items-start gap-1">
        <span id={nameID} className="wrap-anywhere text-sm font-medium">{capability.name}</span>
        {capability.description && <p className="wrap-anywhere text-xs text-stone-600 dark:text-[#adadad]">{capability.description}</p>}
        <Badge variant={granted ? "secondary" : "outline"}>{granted ? "已授权" : "未授权"}</Badge>
      </div>
      {editable && (
        <Button type="button" variant="outline" size="lg" disabled={disabled} aria-describedby={nameID} onClick={() => change(!granted)}>
          {granted ? "撤销授权" : "授权"}
        </Button>
      )}
    </li>
  );
}
