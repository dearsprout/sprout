import { Check, ChevronRight, ChevronsUpDown, Plus, Search } from "@/components/ui/icons";
import { DropdownMenu, Tabs } from "radix-ui";
import { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Loading, PageLoadError } from "@/components/ui/feedback";
import { api, APIError, streamConnectorUpdates } from "@/client/api";
import type { Connector, ConnectorAccount, ConnectorMethod, ConnectorMethodPermission, ConnectorMethodPermissionMode, ConnectorMethodPermissions, ConnectorScopeStatus } from "@/client/api";
import { ConfirmSheet, Spinner, sheetAction } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { Input } from "@/components/ui/input";
import { useToast } from "@/components/ui/toast";
import { errorMessage } from "@/client/format";
import { cn } from "@/lib/utils";
import { ConnectSheet, connectsInApp, isConnected, offersConnection } from "./connector-connect";
import { ConnectorMark } from "./connector-mark";
import { useConnectorOAuth } from "./connector-oauth";
import type { useServiceConnection } from "@/features/connection/use-service-connection";

type ServiceStatus = ReturnType<typeof useServiceConnection>["status"];
type ConnectorTab = "catalog" | "authorized";
type ConnectorCategory = NonNullable<Connector["category"]>;
export type ConnectorDirectoryView = { query: string; category?: ConnectorCategory };
type ReadResult<T> = { data: T } | { error: unknown };

// iOS `SettingsCard` and its rows: a white 21 pt card, 54 pt rows, a hairline that starts at the text.
const card = "overflow-hidden rounded-[21px] bg-white dark:bg-[#262626]";
const focusInset = "outline-offset-[-2px] focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400";
const actionRow = `flex min-h-[54px] w-full items-center px-[18px] py-2.5 text-start text-[17px] wrap-anywhere active:opacity-50 disabled:text-[#676c6c] dark:disabled:text-[#adadad] ${focusInset}`;
const accentText = "text-[#0264d4] dark:text-[#1493ff]";
const dangerText = "text-[#c02038] dark:text-[#ff5a66]";
const secondaryText = "text-[#676c6c] dark:text-[#adadad]";
const noticeText = "text-[#c93400] dark:text-[#ff9f0a]";
const footnote = "text-[13px] leading-[18px]";
const tabClass = `min-h-9 min-w-0 rounded-full px-3 text-[15px] font-semibold ${focusInset} data-[state=active]:bg-[#ececec] dark:data-[state=active]:bg-[#3b3b3b]`;

function useRefresh(serviceStatus: ServiceStatus, streamConnected?: boolean) {
  const [read, setRead] = useState({ revision: 0, recovered: false });
  const previous = useRef({ serviceStatus, streamConnected });
  const refresh = useCallback(() => setRead(({ revision }) => ({ revision: revision + 1, recovered: false })), []);
  const recover = useCallback(() => setRead((current) =>
    current.recovered ? current : { revision: current.revision + 1, recovered: true }), []);
  const resetRecovery = useCallback(() => setRead((current) =>
    current.recovered ? { ...current, recovered: false } : current), []);

  useEffect(() => {
    const last = previous.current;
    previous.current = { serviceStatus, streamConnected };
    const recoveredService = serviceStatus === "ready" && (last.serviceStatus === "unconnected" || last.serviceStatus === "disconnected");
    const recoveredStream = streamConnected === true && last.streamConnected === false;
    if (recoveredService || recoveredStream) refresh();
  }, [serviceStatus, streamConnected, refresh]);

  useEffect(() => {
    function onVisible() {
      if (document.visibilityState === "visible") refresh();
    }
    window.addEventListener("online", refresh);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.removeEventListener("online", refresh);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [refresh]);

  useEffect(() => {
    if (serviceStatus !== "ready") return;
    let stop: (() => void) | undefined;
    function watchVisible() {
      if (document.visibilityState === "visible") {
        stop ??= streamConnectorUpdates(refresh);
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
  }, [serviceStatus, refresh]);

  return { revision: read.revision, canRecover: !read.recovered, refresh, recover, resetRecovery };
}

function useRead<T>(load: (signal: AbortSignal) => Promise<T>): ReadResult<T> | undefined {
  const [result, setResult] = useState<ReadResult<T>>();
  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal).then((data) => {
      if (!controller.signal.aborted) setResult({ data });
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setResult({ error });
    });
    return () => controller.abort();
  }, [load]);
  return result;
}

function notFound(error: unknown) {
  return error instanceof APIError && error.status === 404;
}

function Divider({ inset = 18 }: { inset?: number }) {
  return <div aria-hidden="true" style={{ marginInlineStart: inset }} className="me-[18px] h-px bg-black/8 dark:bg-white/12" />;
}

/** What needs attention. A working connection says nothing. */
function ConnectorNotices({ connector, needsReauth = connector.needsReauth, unavailable }: { connector: Connector; needsReauth?: boolean; unavailable?: string }) {
  const notice = unavailable ?? (!connector.available && connector.state !== "coming_soon" && connector.unavailableReason !== "coming_soon" ? "暂不可用" : undefined);
  return <>
    {connector.state === "coming_soon" && <span className={cn(footnote, secondaryText)}>即将推出</span>}
    {notice && <span className={cn(footnote, noticeText)}>{notice}</span>}
    {needsReauth && <span className={cn(footnote, noticeText)}>需要重新连接</span>}
  </>;
}

export function ConnectorSettings({ serviceStatus, streamConnected, tab, selectTab, view, onChangeView, open, assistant }: {
  assistant?: string;
  serviceStatus: ServiceStatus;
  streamConnected?: boolean;
  tab: ConnectorTab;
  selectTab: (value: ConnectorTab) => void;
  view: ConnectorDirectoryView;
  onChangeView: (value: ConnectorDirectoryView) => void;
  open: (id: string) => void;
}) {
  const { revision, refresh } = useRefresh(serviceStatus, streamConnected);
  const { query, category } = view;
  const [connecting, setConnecting] = useState<Connector>();
  const toast = useToast();
  const root = useRef<HTMLDivElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const returnCategory = useRef<string | undefined>(undefined);
  const term = query.trim();
  const inDirectory = !term && !category;

  useLayoutEffect(() => {
    if (!category && returnCategory.current) {
      const opener = root.current?.querySelector<HTMLButtonElement>(`[data-connector-category-open="${CSS.escape(returnCategory.current)}"]`);
      (opener ?? searchInput.current)?.focus();
      returnCategory.current = undefined;
    }
  }, [category]);

  /** One that can be connected here opens the connection card, the others their details. */
  function select(connector: Connector) {
    if (serviceStatus === "ready" && offersConnection(connector)) setConnecting(connector);
    else open(connector.id);
  }

  function showCategory(value: ConnectorCategory) {
    returnCategory.current = value.id;
    onChangeView({ query: "", category: value });
  }

  return (
    <div ref={root} className="flex flex-col gap-4">
      <div className="relative">
        <Search aria-hidden="true" className="pointer-events-none absolute start-3.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input ref={searchInput} type="search" aria-label="搜索连接器" placeholder="搜索连接器" value={query}
          data-testid="connector-search" onChange={(event) => onChangeView({ ...view, query: event.currentTarget.value })}
          className="min-h-11 rounded-full border-transparent bg-white ps-10 pe-11 text-[17px] dark:bg-[#262626] [&::-webkit-search-cancel-button]:hidden" />
        {query && (
          <Button type="button" size="icon-xs" variant="quiet" aria-label="清空搜索" data-testid="connector-search-clear"
            className="absolute end-2 top-1/2 -translate-y-1/2" onClick={() => { onChangeView({ ...view, query: "" }); searchInput.current?.focus(); }}>
            <Glyph name="close" size={18} />
          </Button>
        )}
      </div>
      <Tabs.Root value={tab} onValueChange={(value) => selectTab(value === "authorized" ? "authorized" : "catalog")} className="flex flex-col gap-4">
        {inDirectory && (
          <Tabs.List aria-label="连接器状态" data-testid="connector-segments" className="grid grid-cols-2 gap-0.5 rounded-full bg-white p-[3px] dark:bg-[#262626]">
            <Tabs.Trigger value="catalog" className={tabClass}>可连接</Tabs.Trigger>
            <Tabs.Trigger value="authorized" className={tabClass}>已连接</Tabs.Trigger>
          </Tabs.List>
        )}
        <ConnectorDirectory revision={revision} term={term} tab={tab} category={category} connecting={connecting?.id} openCategory={showCategory}
          open={select} retry={refresh} notify={toast.show} />
      </Tabs.Root>
      {connecting && <ConnectSheet connector={connecting} assistant={assistant} close={(connected) => {
        setConnecting(undefined);
        refresh();
        toast.show(connected ? `已连接${connecting.name}` : "已取消连接");
      }} />}
      {toast.view}
    </div>
  );
}

type DirectoryActions = { connecting?: string; open: (connector: Connector) => void };

function ConnectorDirectory({ revision, term, tab, category, openCategory, retry, notify, ...actions }: DirectoryActions & {
  revision: number;
  term: string;
  tab: ConnectorTab;
  category?: ConnectorCategory;
  openCategory: (category: ConnectorCategory) => void;
  retry: () => void;
  notify: (text: string) => void;
}) {
  const [entries, setEntries] = useState<Connector[]>();
  const [failed, setFailed] = useState(false);
  const shown = useRef(false);
  // The list stays while it is read again, so nothing jumps; a failed refresh only says so.
  useEffect(() => {
    const controller = new AbortController();
    void api.connectors(controller.signal).then((rows) => {
      if (controller.signal.aborted) return;
      if (!Array.isArray(rows)) throw new Error();
      shown.current = true;
      setEntries(rows);
      setFailed(false);
    }).catch(() => {
      if (controller.signal.aborted) return;
      if (shown.current) notify("连接器加载失败");
      else setFailed(true);
    });
    return () => controller.abort();
  }, [revision, notify]);

  const panel = (content: ReactNode) => term || category ? content : <Tabs.Content value={tab} className="outline-none">{content}</Tabs.Content>;
  if (!entries) {
    return panel(failed ? <div className="pt-9"><PageLoadError message="连接器加载失败" retry={retry} /></div>
      : <div data-testid="connector-directory-loading" ><Loading page /></div>);
  }

  const items = entries.filter((connector) => !category || connector.category?.id === category.id);
  if (term) {
    const match = term.toLocaleLowerCase();
    const results = items.filter((connector) =>
      [connector.id, connector.name, connector.description].some((value) => value.toLocaleLowerCase().includes(match)));
    return <section aria-label="搜索结果" data-testid="connector-search-results">
      {results.length ? <ConnectorList connectors={results} {...actions} /> : <Empty testID="connector-search-empty">找不到有关“{term}”的结果。</Empty>}
    </section>;
  }
  if (entries.length === 0) return panel(<Empty>当前服务没有可查看的连接器。</Empty>);
  if (tab === "authorized") {
    const linked = items.filter(({ state }) => state === "connected");
    return panel(linked.length ? <ConnectorList connectors={linked} {...actions} /> : <Empty>没有已连接的连接器。</Empty>);
  }

  const available = items.filter(({ state }) => state !== "connected");
  const featured = available.filter((connector) => connector.featured);
  const regular = available.filter((connector) => !connector.featured);
  if (available.length === 0) return panel(<Empty>{category ? "此类别没有可连接的连接器。" : "没有可连接的连接器。"}</Empty>);
  const categories = new Map<string, { category: ConnectorCategory; items: Connector[] }>();
  for (const connector of regular) {
    if (!connector.category) continue;
    const known = categories.get(connector.category.id);
    if (known) known.items.push(connector);
    else categories.set(connector.category.id, { category: connector.category, items: [connector] });
  }
  const uncategorized = regular.filter((connector) => !connector.category);
  return panel(<div className="flex flex-col gap-6 pt-2" data-testid={category && "connector-category-results"} data-category-id={category?.id}>
    {featured.length > 0 && <DirectorySection title="精选" testID="connector-featured"><ConnectorList connectors={featured} featured {...actions} /></DirectorySection>}
    {category ? regular.length > 0 && <ConnectorList connectors={regular} {...actions} /> : <>
      {Array.from(categories.values(), ({ category, items }) => (
        <DirectorySection key={category.id} title={category.title} testID="connector-category" id={category.id}
          all={items.length > 5 && <button type="button" data-connector-category-open={category.id} aria-label={`查看全部${category.title}连接器`}
            onClick={() => openCategory(category)} className={cn("flex items-center gap-1 rounded-lg pe-3 text-[15px]", secondaryText, focusInset)}>
            查看全部<ChevronRight aria-hidden="true" className="size-4 rtl:rotate-180" />
          </button>}>
          <ConnectorList connectors={items.slice(0, 5)} {...actions} />
        </DirectorySection>
      ))}
      {uncategorized.length > 0 && <DirectorySection title="可连接"><ConnectorList connectors={uncategorized} {...actions} /></DirectorySection>}
    </>}
  </div>);
}

function Empty({ children, testID }: { children: ReactNode; testID?: string }) {
  return <p role="status" data-testid={testID} className={cn("wrap-anywhere px-4 pt-[18px] text-center text-[15px] leading-5", secondaryText)}>{children}</p>;
}

function DirectorySection({ title, all, id, testID, children }: { title: string; all?: ReactNode; id?: string; testID?: string; children: ReactNode }) {
  return <section aria-label={title} data-testid={testID} data-category-id={id} className="flex flex-col gap-2.5">
    <div className="flex min-w-0 items-center justify-between gap-2 ps-3">
      <h2 className="min-w-0 wrap-anywhere text-[17px] leading-[22px] font-semibold">{title}</h2>
      {all}
    </div>
    {children}
  </section>;
}

function ConnectorList({ connectors, connecting, open, featured = false }: DirectoryActions & { connectors: Connector[]; featured?: boolean }) {
  return <ul aria-label="连接器目录" className={card}>
    {connectors.map((connector, index) => <li key={connector.id}>
      {index > 0 && !featured && <Divider inset={58} />}
      <button type="button" data-connector-id={connector.id} onClick={() => open(connector)}
        className={cn("flex w-full items-center gap-3 px-3.5 py-2 text-start active:opacity-50", focusInset, featured ? "min-h-[82px]" : "min-h-14")}>
        {!featured && <ConnectorMark connector={connector} size={32} />}
        <span className="flex min-w-0 flex-1 flex-col gap-[3px]">
          <span className="text-[17px] leading-[22px] wrap-anywhere">{connector.name}</span>
          {featured && connector.description && <span className={cn(footnote, secondaryText, "wrap-anywhere")}>{connector.description}</span>}
          <ConnectorNotices connector={connector} />
        </span>
        {connecting === connector.id ? <><Spinner className={secondaryText} /><span className="sr-only">正在连接</span></>
          : featured ? <ConnectorMark connector={connector} size={56} />
          : offersConnection(connector) ? <span className={cn("shrink-0 text-[17px]", accentText)}>{connector.needsReauth ? "重新连接" : "连接"}</span>
          : <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-[#b0b3b4] rtl:rotate-180 dark:text-[#6b6b6e]" />}
      </button>
    </li>)}
  </ul>;
}

type ConnectorAccountChange =
  | { kind: "disconnect"; name: string; allAccounts: boolean; connection?: Connector["connection"]["type"] }
  | { kind: "unlink"; accountId: string; name: string; connector: string };
type ConnectorChange = ConnectorAccountChange | { kind: "reset_permissions"; permissionRevision: string };
type MethodPermissionView = {
  snapshot?: ConnectorMethodPermissions;
  loading: boolean;
  error?: string;
  notice?: string;
  editable: boolean;
  locked: boolean;
  retry: () => void;
  change: (method: string, mode: ConnectorMethodPermissionMode) => void;
  reset: () => void;
};

const methodModeLabels: Record<ConnectorMethodPermissionMode, string> = { allow: "允许", ask: "询问", deny: "拒绝" };

function isMethodMode(value: unknown): value is ConnectorMethodPermissionMode {
  return typeof value === "string" && Object.hasOwn(methodModeLabels, value);
}

function methodPermissionMethods(snapshot: ConnectorMethodPermissions) {
  return snapshot.sections.flatMap(({ groups }) => groups.flatMap(({ methods }) => methods));
}

function validateMethodPermissions(snapshot: ConnectorMethodPermissions) {
  if (typeof snapshot?.revision !== "string" || !snapshot.revision || !Array.isArray(snapshot.sections)) throw new Error();
  const ids = new Set<string>();
  for (const section of snapshot.sections) {
    if ((section.label !== undefined && typeof section.label !== "string") || !Array.isArray(section.groups)) throw new Error();
    for (const group of section.groups) {
      if ((group.label !== undefined && typeof group.label !== "string") || !Array.isArray(group.methods)) throw new Error();
      for (const method of group.methods) {
        if (typeof method.key !== "string" || !method.key || ids.has(method.key) ||
            (method.label !== undefined && typeof method.label !== "string") || !isMethodMode(method.mode) ||
            !Array.isArray(method.modeOptions) || typeof method.restricted !== "boolean") throw new Error();
        ids.add(method.key);
      }
    }
  }
  return snapshot;
}

function methodPermissionWriteError(error: unknown) {
  if (error instanceof APIError) {
    if (error.status === 409) return "操作权限已在其他位置更新。请查看最新设置。";
    if (error.status === 403) return "当前服务拒绝修改操作权限。请查看最新设置。";
  }
  return "无法确认权限保存结果。请查看最新设置。";
}

/** Title and text of the question before a change, and the word on its button (iOS `AccountChange`). */
function changeQuestion(change: ConnectorChange) {
  if (change.kind === "reset_permissions") return { title: "恢复默认权限？", message: "此连接器的所有操作权限将恢复为默认设置。", action: "恢复默认权限" };
  const kept = (name: string) => `断开后，Sprout 不能再使用${name}。之前聊天里的内容会保留。`;
  if (change.kind === "unlink") return { title: `移除账号 ${change.name}？`, message: `${kept(change.connector)}\n\n你也可以在 ${change.connector} 的账号设置中移除 Sprout 的权限。`, action: "移除账号" };
  const more = change.connection === "device" ? "所有 iPhone 都会断开连接，Sprout 会清除已同步的数据。手机上的原始内容会保留。"
    : change.connection === "credential" || change.connection === "sign_in" ? "再次使用时需要重新连接。"
    : `你也可以在 ${change.name} 的账号设置中移除 Sprout 的权限。`;
  return { title: change.allAccounts ? `断开 ${change.name} 的全部账号？` : `断开${change.name}？`, message: `${kept(change.name)}\n\n${more}`, action: "断开" };
}

export function ConnectorDetails({ id, serviceStatus, streamConnected, assistant }: {
  assistant?: string;
  id: string;
  serviceStatus: ServiceStatus;
  streamConnected?: boolean;
}) {
  const { revision, canRecover, refresh, recover, resetRecovery } = useRefresh(serviceStatus, streamConnected);
  const [preferred, setPreferred] = useState<string>();
  const [connectFailure, setConnectFailure] = useState<string>();
  const [confirmation, setConfirmation] = useState<{ change: ConnectorChange; revision: number }>();
  const [changing, setChanging] = useState(false);
  const changeLocked = useRef(false);
  const clearPreference = useCallback(() => setPreferred(undefined), []);
  const [methodAccess, setMethodAccess] = useState({ readable: false, editable: false });
  const [methodReadGeneration, setMethodReadGeneration] = useState(0);
  const [methodNotice, setMethodNotice] = useState<string>();
  const reloadMethods = useCallback(() => setMethodReadGeneration((previous) => previous + 1), []);
  const reportMethodAccess = useCallback((readable: boolean, editable: boolean) =>
    setMethodAccess((old) => old.readable === readable && old.editable === editable ? old : { readable, editable }), []);
  const loadMethodPermissions = useCallback(async (signal: AbortSignal) => {
    if (!methodAccess.readable) return;
    try {
      return { revision, generation: methodReadGeneration, snapshot: validateMethodPermissions(await api.connectorMethodPermissions(id, signal)) };
    } catch (error) {
      return { revision, generation: methodReadGeneration, error };
    }
  }, [id, methodAccess.readable, revision, methodReadGeneration]);
  const methodRead = useRead(loadMethodPermissions);
  const methodResult = methodRead && "data" in methodRead ? methodRead.data : undefined;
  const currentMethods = methodResult?.revision === revision && methodResult.generation === methodReadGeneration
    ? methodResult : undefined;
  const methodSnapshot = currentMethods?.snapshot;

  async function writePermissions(change: { methodId: string; mode: ConnectorMethodPermissionMode } | undefined, expectedRevision: string) {
    if (changeLocked.current || !methodAccess.editable || !methodSnapshot || methodSnapshot.revision !== expectedRevision) return;
    const methods = methodPermissionMethods(methodSnapshot);
    if (change) {
      const method = methods.find(({ key }) => key === change.methodId);
      if (!method || method.restricted || method.mode === change.mode || !method.modeOptions.includes(change.mode)) return;
    } else if (!methods.some(({ modeSource }) => modeSource === "user_override")) {
      return;
    }
    changeLocked.current = true;
    setChanging(true);
    setMethodNotice(undefined);
    try {
      if (change) await api.updateConnectorMethodPermission(id, change.methodId, change.mode, expectedRevision);
      else await api.resetConnectorMethodPermissions(id, expectedRevision);
    } catch (error) {
      setMethodNotice(methodPermissionWriteError(error));
    } finally {
      // The authoritative read can include changes that arrived while the write was in flight.
      reloadMethods();
      setChanging(false);
      changeLocked.current = false;
      setConfirmation(undefined);
    }
  }

  function select(accountID: string) {
    resetRecovery();
    setPreferred(accountID);
  }

  async function confirmChange() {
    if (!confirmation || changeLocked.current) return;
    if (confirmation.revision !== revision) {
      if (confirmation.change.kind === "reset_permissions") setMethodNotice("操作权限已在其他位置更新。请查看最新设置。");
      else setConnectFailure("连接器状态已变化。请查看最新账号状态。");
      setConfirmation(undefined);
      return;
    }
    const { change } = confirmation;
    if (change.kind === "reset_permissions") {
      if (!methodAccess.editable || !methodSnapshot || methodSnapshot.revision !== change.permissionRevision ||
          !methodPermissionMethods(methodSnapshot).some(({ modeSource }) => modeSource === "user_override")) {
        setMethodNotice("操作权限已在其他位置更新。请查看最新设置。");
        setConfirmation(undefined);
        return;
      }
      await writePermissions(undefined, change.permissionRevision);
      return;
    }
    changeLocked.current = true;
    setChanging(true);
    setConnectFailure(undefined);
    try {
      if (change.kind === "disconnect") {
        const receipt = await api.connectorDisconnect(id);
        if (receipt?.ok !== true || receipt.id !== id || receipt.disconnected !== true) throw new Error();
      } else {
        const receipt = await api.connectorUnlink(id, change.accountId);
        if (receipt?.unlinked !== true) throw new Error();
      }
    } catch {
      setConnectFailure("无法确认操作结果。请查看最新账号状态。");
    } finally {
      changeLocked.current = false;
      setChanging(false);
      setConfirmation(undefined);
      refresh();
    }
  }

  const question = confirmation && changeQuestion(confirmation.change);
  const methodView: MethodPermissionView = {
    snapshot: methodResult?.snapshot,
    loading: !currentMethods && !methodResult?.snapshot,
    error: currentMethods && "error" in currentMethods ? "权限加载失败" : undefined,
    notice: methodNotice,
    editable: methodAccess.editable,
    locked: confirmation !== undefined || changing || !currentMethods,
    retry: reloadMethods,
    change: (methodId, mode) => { if (methodSnapshot && !confirmation) void writePermissions({ methodId, mode }, methodSnapshot.revision); },
    reset: () => {
      if (methodSnapshot && !changeLocked.current) {
        setConfirmation({ change: { kind: "reset_permissions", permissionRevision: methodSnapshot.revision }, revision });
      }
    },
  };
  return (
    <>
      <ConnectorDetailSnapshot key={id} assistant={assistant} busy={changing ? confirmation?.change.kind : undefined} serviceReady={serviceStatus === "ready"} revision={revision} id={id} preferred={preferred} select={select} clearPreference={clearPreference}
        connectFailure={connectFailure} setConnectFailure={setConnectFailure}
        retry={refresh} canRecover={canRecover} recover={recover} actionsLocked={confirmation !== undefined || changing}
        methodView={methodView} reportMethodAccess={reportMethodAccess}
        requestChange={(change) => setConfirmation({ change, revision })} />
      {confirmation && question && <ConfirmSheet {...question} pending={changing} confirm={() => void confirmChange()} close={() => setConfirmation(undefined)}
        testID={confirmation.change.kind === "reset_permissions" ? "connector-method-permissions-confirm-reset" : "connector-account-confirm"} />}
    </>
  );
}

function ConnectorDetailSnapshot({ id, revision, preferred, select, clearPreference, connectFailure, setConnectFailure, retry, canRecover, recover,
  actionsLocked, requestChange, methodView, reportMethodAccess, assistant, busy, serviceReady }: {
  assistant?: string;
  /** The confirmed change being carried out. */
  busy?: ConnectorChange["kind"];
  serviceReady: boolean;
  revision: number;
  id: string;
  preferred?: string;
  select: (accountID: string) => void;
  clearPreference: () => void;
  connectFailure?: string;
  setConnectFailure: (message: string | undefined) => void;
  retry: () => void;
  canRecover: boolean;
  recover: () => void;
  actionsLocked: boolean;
  requestChange: (change: ConnectorAccountChange) => void;
  methodView: MethodPermissionView;
  reportMethodAccess: (readable: boolean, editable: boolean) => void;
}) {
  const load = useCallback(async (signal: AbortSignal) => {
    const connector = await api.connector(id, signal);
    if (connector.id !== id) throw new Error("连接器快照不一致");
    if (connector.managementKind !== "auth" || !connector.supportsMultipleAccounts) return { connector };
    try {
      const accounts = await api.connectorAccounts(id, signal);
      if (!Array.isArray(accounts)) throw new Error("连接器账号列表格式错误");
      return { connector, accounts };
    } catch (error) {
      if (!signal.aborted && notFound(error)) recover();
      throw error;
    }
  }, [id, recover, revision]);

  const read = useRead(load);
  const [connecting, setConnecting] = useState<Connector>();
  const toast = useToast();
  const oauth = useConnectorOAuth(retry, setConnectFailure);
  const [requesting, setRequesting] = useState(false);
  const installing = Boolean(read && "data" in read && read.data.connector.installation?.state === "installing");
  // Finishes on the service; the connector becomes available without another tap.
  useEffect(() => {
    if (!installing) return;
    const timer = window.setTimeout(retry, 2000);
    return () => window.clearTimeout(timer);
  }, [installing, read, retry]);
  async function install() {
    setRequesting(true);
    setConnectFailure(undefined);
    try {
      await api.installConnector(id);
    } catch (error) {
      setConnectFailure(errorMessage(error));
    } finally {
      setRequesting(false);
      retry();
    }
  }
  const accounts = read && "data" in read ? read.data.accounts : undefined;
  const actions = read && "data" in read ? read.data.connector.allowedActions : undefined;
  const methodReadable = actions?.includes("method_permissions") ?? false;
  const methodEditable = methodReadable && actions?.includes("edit_method_permissions") === true;
  const methodPolicy = methodReadable
    ? { ...methodView, editable: methodEditable && methodView.editable, locked: methodView.locked || oauth.opening !== undefined }
    : undefined;
  useEffect(() => {
    if (preferred && read && "data" in read && !accounts?.some((account) => account.id === preferred)) clearPreference();
  }, [accounts, clearPreference, preferred, read]);
  useEffect(() => {
    if (read) reportMethodAccess(methodReadable, methodEditable);
  }, [read, methodReadable, methodEditable, reportMethodAccess]);

  if (!read) return <Loading page />;
  if ("error" in read) {
    return <div className="pt-9"><PageLoadError message={notFound(read.error) ? "该连接器已不可用。" : "连接器详情加载失败"} retry={retry} /></div>;
  }

  const { connector } = read.data;
  const account = accounts?.find(({ id: accountID }) => accountID === preferred)
    ?? accounts?.find(({ isDefault }) => isDefault)
    ?? (accounts?.length === 1 ? accounts[0] : undefined);
  const needsReauth = connector.supportsMultipleAccounts ? account?.needsReauth === true : connector.needsReauth;
  const canConnect = offersConnection(connector);
  // A connector that runs a program says what is wrong in words. The others only have a code.
  const unavailableLabel = !connector.available && connector.unavailableReason && /[^\x00-\x7f]/.test(connector.unavailableReason)
    ? connector.unavailableReason : undefined;
  const installation = connector.installation;
  const canReconnect = connector.allowedActions.includes("reconnect") && needsReauth;
  const canGrantScope = connector.allowedActions.includes("grant_scope") && connector.state === "connected" &&
    (connector.supportsMultipleAccounts ? !!account && !account.needsReauth : !connector.needsReauth);
  const canAddAccount = connector.supportsMultipleAccounts && connector.allowedActions.includes("add_account");
  const canDisconnect = connector.allowedActions.includes("disconnect");
  const unlinkAccount = connector.supportsMultipleAccounts && connector.allowedActions.includes("unlink") ? account : undefined;
  const buttonsDisabled = oauth.opening !== undefined || actionsLocked;
  const onPhone = connector.connection?.type === "device" && !isConnected(connector);
  const selectionMissing = Boolean(accounts && accounts.length > 1 && !account);
  const accountID = connector.supportsMultipleAccounts ? account?.id : undefined;
  const resettable = methodPolicy?.snapshot && methodPolicy.editable &&
    methodPermissionMethods(methodPolicy.snapshot).some(({ modeSource }) => modeSource === "user_override");

  return (
    <>
      <section className={cn("flex flex-col items-center gap-1.5 text-center text-[15px] leading-5", secondaryText)}>
        <span className="mb-2"><ConnectorMark connector={connector} size={56} /></span>
        <h2 className="text-[22px] leading-7 font-bold wrap-anywhere text-[#101010] dark:text-[#f4f4f4]">{connector.name}</h2>
        {connector.description && <p className="wrap-anywhere">{connector.description}</p>}
        <ConnectorNotices connector={connector} needsReauth={needsReauth} unavailable={unavailableLabel} />
        {connector.managementKind === "policy_only" && <p className={footnote}>此连接器使用当前实例的权限。</p>}
        {connector.lastSyncedAt && connector.state === "connected" && <p className={footnote}>最近同步：<time dateTime={connector.lastSyncedAt}>{ago(connector.lastSyncedAt)}</time></p>}
        {onPhone && <p className={footnote}>在 iPhone 上的 Sprout 中连接。</p>}
        {connector.allowedActions.length === 0 && <p className={footnote}>当前仅支持查看。</p>}
        {installation?.state === "failed" && <p role="alert" className={footnote}>{installation.error ?? "安装没有完成，请再试一次。"}</p>}
        {installation ? <button type="button" className={cn(sheetAction, "mt-3")} data-testid="connector-install"
          disabled={requesting || installing || !serviceReady || !connector.allowedActions.includes("install")} onClick={() => void install()}>
          {requesting || installing ? `正在安装 ${installation.name}…` : `安装 ${installation.name}`}</button>
          : canConnect ? <button type="button" className={cn(sheetAction, "mt-3")} disabled={buttonsDisabled || !serviceReady} data-testid="connector-connect"
          onClick={() => { setConnectFailure(undefined); setConnecting(connector); }}>{connector.needsReauth ? "重新连接" : "连接"}</button>
          : canReconnect && <button type="button" className={cn(sheetAction, "mt-3")} disabled={buttonsDisabled} data-testid="connector-reconnect"
            onClick={() => void oauth.open("reconnect", (signal) => api.connectorReconnect(connector.id, accountID, signal))}>
            {oauth.opening === "reconnect" ? "正在打开授权页面…" : "重新授权"}
          </button>}
        {connectFailure && <p role="alert" className={footnote}>{connectFailure}</p>}
      </section>
      {accounts && (accounts.length > 0 || canAddAccount) && <AccountList accounts={accounts} selected={account} disabled={actionsLocked}
        select={(accountID) => { oauth.cancel(); setConnectFailure(undefined); select(accountID); }}
        adding={oauth.opening === "add_account"} addDisabled={buttonsDisabled}
        add={canAddAccount ? () => void oauth.open("add_account", (signal) => api.connectorAddAccount(connector.id, signal)) : undefined} />}
      {connectsInApp(connector) || selectionMissing ? <>
        {selectionMissing && <p className={cn("text-[15px] leading-5", secondaryText)}>请选择账号查看授权。</p>}
        <PermissionList methods={[]} methodPolicy={methodPolicy} />
      </> : connector.methods.length > 0 || methodPolicy ? (
        <ConnectorPermissions key={account?.id} connector={connector} accountID={account?.id} retry={retry} canRecover={canRecover} recover={recover}
          oauth={canGrantScope ? oauth : undefined} actionsLocked={actionsLocked} methodPolicy={methodPolicy} />
      ) : null}
      {resettable && <div className={card}>
        <button type="button" className={cn(actionRow, accentText)} disabled={methodPolicy?.locked}
          data-testid="connector-method-permissions-reset" onClick={methodPolicy?.reset}>恢复默认权限</button>
      </div>}
      {(unlinkAccount || canDisconnect) && <div className={card}>
        {unlinkAccount && <button type="button" className={cn(actionRow, dangerText)} disabled={buttonsDisabled} data-testid="connector-unlink"
          onClick={() => requestChange({ kind: "unlink", name: unlinkAccount.name, accountId: unlinkAccount.id, connector: connector.name })}>
          {busy === "unlink" ? "正在处理…" : "移除账号"}
        </button>}
        {unlinkAccount && canDisconnect && <Divider />}
        {canDisconnect && <button type="button" className={cn(actionRow, dangerText)} disabled={buttonsDisabled} data-testid="connector-disconnect"
          onClick={() => requestChange({ kind: "disconnect", name: connector.name, allAccounts: connector.supportsMultipleAccounts, connection: connector.connection?.type })}>
          {busy === "disconnect" ? "正在处理…" : connector.supportsMultipleAccounts ? "断开全部账号" : "断开"}
        </button>}
      </div>}
      {connecting && <ConnectSheet connector={connecting} assistant={assistant} close={(connected) => {
        setConnecting(undefined);
        retry();
        if (connected) toast.show(`已连接${connecting.name}`);
      }} />}
      {toast.view}
    </>
  );
}

const relative = new Intl.RelativeTimeFormat("zh-CN", { numeric: "auto" });
function ago(value: string) {
  const seconds = Math.min(0, (Date.parse(value) - Date.now()) / 1000);
  if (seconds > -60) return "刚刚";
  if (seconds > -3600) return relative.format(Math.round(seconds / 60), "minute");
  if (seconds > -86400) return relative.format(Math.round(seconds / 3600), "hour");
  return relative.format(Math.round(seconds / 86400), "day");
}

function AccountList({ accounts, selected, select, disabled, add, adding, addDisabled }: {
  accounts: ConnectorAccount[];
  selected?: ConnectorAccount;
  select: (id: string) => void;
  disabled: boolean;
  add?: () => void;
  adding: boolean;
  addDisabled: boolean;
}) {
  const row = cn("flex min-h-[62px] w-full items-center gap-3 px-[18px] py-2.5 text-start text-[17px] active:opacity-50", focusInset);
  const circle = "grid size-[42px] shrink-0 place-items-center rounded-full bg-[#ececec] dark:bg-[#3b3b3b]";
  return <div role="group" aria-label="账号" className={card}>
    {accounts.map((account, index) => <Fragment key={account.id}>
      {index > 0 && <Divider inset={72} />}
      <button type="button" disabled={disabled} aria-pressed={account.id === selected?.id} data-testid={`connector-account-${account.id}`}
        onClick={() => { if (account.id !== selected?.id) select(account.id); }} className={row}>
        <span aria-hidden="true" className={cn(circle, "text-[15px] font-medium", secondaryText)}>{account.name.charAt(0).toUpperCase()}</span>
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span className="wrap-anywhere">{account.name}</span>
          {account.isDefault && <span className={cn(footnote, secondaryText)}>默认</span>}
          {account.needsReauth && <span className={cn(footnote, noticeText)}>需要重新授权</span>}
        </span>
        {accounts.length > 1 && account.id === selected?.id && <Check aria-hidden="true" className={cn("size-5 shrink-0", accentText)} />}
      </button>
    </Fragment>)}
    {add && <>
      {accounts.length > 0 && <Divider inset={72} />}
      <button type="button" disabled={addDisabled} onClick={add} data-testid="connector-add-account" className={cn(row, accentText, "disabled:opacity-60")}>
        <span aria-hidden="true" className={circle}><Plus className="size-5" /></span>
        {adding ? "正在打开授权页面…" : "添加账号"}
      </button>
    </>}
  </div>;
}

function ConnectorPermissions({ connector, accountID, retry, canRecover, recover, oauth, actionsLocked, methodPolicy }: {
  connector: Connector;
  accountID?: string;
  retry: () => void;
  canRecover: boolean;
  recover: () => void;
  oauth?: ReturnType<typeof useConnectorOAuth>;
  actionsLocked: boolean;
  methodPolicy?: MethodPermissionView;
}) {
  const load = useCallback(async (signal: AbortSignal) => {
    try {
      const statuses = await Promise.all(connector.methods.map(async (method) => {
        try {
          const status = await api.connectorScopeStatus(connector.id, method.id, accountID, signal);
          if (accountID !== undefined && status.accountId !== accountID) throw new Error("账号快照不一致");
          return { methodID: method.id, status };
        } catch (error) {
          if (canRecover && notFound(error)) throw error;
          return { error };
        }
      }));
      const snapshots = new Map<string, ConnectorScopeStatus>();
      let missing = false;
      for (const result of statuses) {
        if (result.status) snapshots.set(result.methodID, result.status);
        else if (notFound(result.error)) missing = true;
      }
      return { snapshots, failed: snapshots.size !== connector.methods.length, missing };
    } catch (error) {
      if (!signal.aborted && notFound(error)) recover();
      throw error;
    }
  }, [connector, accountID, canRecover, recover]);

  const read = useRead(load);
  const data = read && "data" in read ? read.data : undefined;
  const error = read && "error" in read ? read.error : undefined;
  return (
    <PermissionList methods={connector.methods} scopes={data?.snapshots} methodPolicy={methodPolicy} loading={!read}
      failure={error || data?.failed ? { message: data?.missing || notFound(error) ? "连接器、账号或操作已变化。" : "权限加载失败", retry } : undefined}
      grant={oauth && ((methodID) => (
        <Button type="button" variant="secondary" className={cn("self-start rounded-full", accentText)} size="sm" disabled={actionsLocked || oauth.opening !== undefined}
          data-testid={`connector-grant-scope-${methodID}`}
          onClick={() => void oauth.open(`scope:${methodID}`, (signal) =>
            api.connectorScopeLink(connector.id, methodID, accountID, signal))}>
          {oauth.opening === `scope:${methodID}` ? "正在打开授权页面…" : "补充授权"}
        </Button>
      ))} />
  );
}

const authorizationLabels = { granted: "已授权", missing: "缺少权限", unknown: "权限未知" } as const;
const authorizationColors = { granted: "text-[#248a3d] dark:text-[#30d158]", missing: noticeText, unknown: secondaryText } as const;

type PermissionRow = { key: string; name: string; method?: ConnectorMethod; rule?: ConnectorMethodPermission };

/** iOS: each group is a card of 54 pt rows under a small title; the rule sits at the end of its row and opens a menu. */
function PermissionList({ methods, scopes, grant, methodPolicy, loading = false, failure }: {
  methods: ConnectorMethod[];
  scopes?: ReadonlyMap<string, ConnectorScopeStatus>;
  grant?: (methodID: string) => ReactNode;
  methodPolicy?: MethodPermissionView;
  loading?: boolean;
  failure?: { message: string; retry: () => void };
}) {
  const section = (key: string, title: string, items: PermissionRow[]) => items.length > 0 && <section key={key} aria-label={title || undefined} className="flex flex-col gap-2">
    {title && <h3 className={cn("ps-[18px]", footnote, secondaryText)}>{title}</h3>}
    <ul aria-label="操作" className={card}>
      {items.map(({ key, name, method, rule }, index) => {
        const scope = method && scopes?.get(method.id);
        const required = scope?.requiredScopes ?? method?.requiredScopes ?? [];
        const granted = scope && scope.status !== "unknown" ? scope.grantedScopes ?? [] : [];
        return <li key={key}>
          {index > 0 && <Divider />}
          <div className="flex min-h-[54px] min-w-0 flex-col justify-center gap-1.5 px-[18px] py-1.5">
            {rule && methodPolicy ? <MethodPermissionControl method={rule} title={name} policy={methodPolicy} />
              : <span className="text-[17px] leading-[22px] wrap-anywhere">{name}</span>}
            {scope && <span className={cn(footnote, authorizationColors[scope.status])}>{authorizationLabels[scope.status]}</span>}
            {method && scopes && required.length > 0 && <span className={cn(footnote, secondaryText, "wrap-anywhere")}>所需权限：{required.join("、")}</span>}
            {granted.length > 0 && <span className={cn(footnote, secondaryText, "wrap-anywhere")}>已授权权限：{granted.join("、")}</span>}
            {method && scope?.status === "missing" && grant?.(method.id)}
          </div>
        </li>;
      })}
    </ul>
  </section>;

  const snapshot = methodPolicy?.snapshot;
  const byID = new Map(methods.map((method) => [method.id, method]));
  const ruled = new Set(snapshot ? methodPermissionMethods(snapshot).map(({ key }) => key) : []);
  const rest = methods.filter(({ id }) => !ruled.has(id)).map((method) => ({ key: method.id, name: method.name, method }));
  return <>
    {failure && <LoadNotice {...failure} />}
    {methodPolicy?.notice && <p role="status" className={cn(footnote, secondaryText)}>{methodPolicy.notice}</p>}
    {methodPolicy?.error && <LoadNotice message={methodPolicy.error} retry={methodPolicy.retry} />}
    {!snapshot && (loading || methodPolicy?.loading) ? <Loading label="正在读取权限" /> : <>
      {snapshot?.sections.map((part, partIndex) => part.groups.map((group, groupIndex) => section(`${partIndex}:${groupIndex}`,
        [groupIndex === 0 ? part.label : undefined, group.label].filter(Boolean).join(" · "),
        group.methods.map((rule) => {
          const method = byID.get(rule.key);
          return { key: rule.key, name: rule.label || method?.name || rule.key, method, rule };
        }))))}
      {section("rest", snapshot ? "其他操作" : "操作权限", rest)}
    </>}
  </>;
}

function LoadNotice({ message, retry }: { message: string; retry: () => void }) {
  return <div className="flex items-center justify-between gap-3">
    <p role="alert" className={cn("min-w-0 text-[15px] leading-5", secondaryText)}>{message}</p>
    <Button type="button" variant="secondary" size="sm" className="rounded-full" onClick={retry}>重试</Button>
  </div>;
}

function MethodPermissionControl({ method, title, policy }: {
  method: ConnectorMethodPermission;
  title: string;
  policy: MethodPermissionView;
}) {
  const options = Array.from(new Set(method.modeOptions.filter(isMethodMode)));
  const row = "flex min-h-[42px] w-full items-center gap-2 text-start text-[17px] leading-[22px]";
  const label = <span className="min-w-0 flex-1 wrap-anywhere">{title}</span>;
  const mode = <span className={cn("shrink-0", secondaryText)}>{methodModeLabels[method.mode]}{method.restricted && " · 受限"}</span>;
  if (!policy.editable || method.restricted || !options.some((option) => option !== method.mode)) return <div className={row}>{label}{mode}</div>;
  return <DropdownMenu.Root modal={false}>
    <DropdownMenu.Trigger disabled={policy.locked} aria-label={`${title}：${methodModeLabels[method.mode]}`} data-testid={`connector-method-permission-${method.key}`}
      className={cn(row, "rounded-lg outline-offset-4 focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400")}>
      {label}{mode}<ChevronsUpDown aria-hidden="true" className={cn("size-4 shrink-0", secondaryText)} />
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4}
        className="sprout-menu z-50 min-w-44 rounded-[22px] border border-black/8 bg-white/95 p-1.5 text-[17px] text-[#101010] shadow-[0_5px_24px_#00000022] backdrop-blur-[24px] dark:border-white/12 dark:bg-[#2c2c2e]/95 dark:text-[#f4f4f4]">
        <DropdownMenu.RadioGroup value={method.mode} onValueChange={(value) => {
          if (!policy.locked && isMethodMode(value)) policy.change(method.key, value);
        }}>
          {options.map((option) => <DropdownMenu.RadioItem key={option} value={option}
            className="flex min-h-11 cursor-default items-center gap-2.5 rounded-2xl px-2.5 outline-none data-highlighted:bg-black/6 dark:data-highlighted:bg-white/10">
            <span aria-hidden="true" className="grid size-5 place-items-center"><DropdownMenu.ItemIndicator><Check className="size-[18px]" /></DropdownMenu.ItemIndicator></span>
            {methodModeLabels[option]}
          </DropdownMenu.RadioItem>)}
        </DropdownMenu.RadioGroup>
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}
