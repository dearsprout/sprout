import { ArrowLeft, ArrowUpRight, Bell, Check, ChevronRight, CircleAlert, CircleHelp, Globe, LayoutGrid, Lock, Paintbrush, ShieldCheck, X } from "@/components/ui/icons";
import { RadioGroup } from "radix-ui";
import { useLayoutEffect, useRef, useState } from "react";
import type { Identity, PagedModelRole, PermissionCategory, Session, ServiceModelSettings as ServiceModelSnapshot } from "@/client/api";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, sheetContentMotion, sheetOverlayMotion } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { PhoneIcon } from "@/components/ui/phone-icon";
import { ConnectorDetails, ConnectorSettings } from "@/features/connectors/connectors";
import type { ConnectorDirectoryView } from "@/features/connectors/connectors";
import { MessageChannels } from "./channels";
import { MacUpdate, ServiceConnectionDetails, ServiceConnectionSummary } from "./service-connection";
import { useServiceConnection } from "@/features/connection/use-service-connection";
import { ModelPages, ServiceModelLinks } from "@/features/models/model-pages";
import type { ModelPage } from "@/features/models/model-pages";
import { modelLabels } from "@/features/models/use-service-models";
import { BrowserSettings, NotificationSettings, VoicePage } from "./settings-sections";
import type { UpdateIdentity } from "@/features/identity/use-identity";
import { AppearanceForm } from "@/features/identity/appearance";
import { SettingsAppearance } from "@/features/identity/settings-appearance";
import { SettingsSkins } from "@/features/identity/settings-skins";
import { PermissionSettings, permissionLabels } from "@/features/permissions/permission-settings";
import { Skills } from "@/features/skills/skills";
import { nativeShell } from "@/lib/native-shell";
import { changePage } from "@/lib/page-transition";
import { useDetents } from "@/components/ui/use-detents";
import { openIssues, repository } from "@/lib/repository";
import { cn } from "@/lib/utils";
import { ServiceUpdate } from "./service-update";
import { AssistantResetSection } from "./assistant-reset-section";
import { GlassIcon } from "@/components/ui/glass-icon";
import { DesktopSettingsNav } from "./desktop-settings-nav";
import { NativeGeneralSettings, NativePermissionSettings } from "./native-preferences";

const titles = {
  root: "设置",
  connection: "服务配置",
  serviceModels: "模型配置",
  modelRole: "模型",
  runtimes: "运行时",
  modelAccount: "提供商详情",
  newModelAccount: "添加提供商",
  connections: "连接器",
  connector: "连接器详情",
  vault: "密码和凭证",
  permissions: "权限",
  permissionInventory: "权限清单",
  channels: "消息渠道",
  channel: "消息渠道详情",
  model: "当前对话模型",
  appearance: "外观",
  skins: "皮肤",
  persona: "角色设定",
  followups: "通知",
  browser: "浏览器",
  voice: "声音",
  skills: "技能",
  traffic: "数据控制",
  support: "帮助与支持",
  files: "文件访问权限",
} as const;

export type SettingsTab = keyof typeof titles;
export type SettingsProps = {
  session?: Session;
  modelOverride?: string;
  models: string[];
  identity: Identity;
  updateIdentity: UpdateIdentity;
  selectModel: (model: string) => void;
  close: () => void;
  initial: SettingsTab;
  initialConnector?: string;
  desktop?: boolean;
  returnFocus?: () => void;
  /** 归档的聊天; the desktop has it in the chat list instead. */
  openArchived?: () => void;
  conversationConnected: boolean;
  applyServiceModels: (snapshot: ServiceModelSnapshot) => void;
};

const groups = [
  [
    // 技能, 密码和凭证 and 消息渠道 are hidden for now.
    { id: "connections", icon: LayoutGrid },
    { id: "permissions", icon: ShieldCheck },
  ],
  [
    { id: "followups", icon: Bell },
    { id: "appearance", icon: Paintbrush },
    { id: "browser", icon: Globe },
    { id: "voice", icon: PhoneIcon },
  ],
  [
    { id: "traffic", icon: Lock },
    { id: "support", icon: CircleHelp },
  ],
] as const;

const headerControl = "absolute top-4 grid size-7 place-items-center rounded-full bg-popover text-foreground shadow-md hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring";
const groupRow = "flex min-h-(--spacing-row) w-full items-center gap-3 border-b border-border px-0.5 py-2 text-start text-base last:border-0 hover:bg-muted focus-visible:rounded-lg focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring";

const modelPages: readonly SettingsTab[] = ["serviceModels", "modelRole", "runtimes", "modelAccount", "newModelAccount"] satisfies ModelPage[];
const isModelPage = (page: SettingsTab): page is ModelPage => modelPages.includes(page);

const unavailable: Partial<Record<SettingsTab, string>> = {
  vault: "当前服务未提供凭证存储库。",
};

/** Wide screens: only the content beside the section list moves. Phones push the whole page, header included (`turn`). */
function slide(element: HTMLElement | null, forward: boolean) {
  if (!element?.animate || window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) return;
  element.animate(forward
    ? [{ transform: "translateX(100%)" }, { transform: "translateX(0)" }]
    : [{ transform: "translateX(-30%)", opacity: 0.5 }, { transform: "translateX(0)", opacity: 1 }],
  { duration: forward ? 350 : 400, easing: "cubic-bezier(0.2, 0.9, 0.3, 1)" });
}

export function SettingsPages({ initial, initialConnector, desktop = false, returnFocus, openArchived, ...props }: SettingsProps) {
  const [pages, setPages] = useState<SettingsTab[]>(() => {
    if (desktop) {
      if (initialConnector && initial === "connections") return ["connections", "connector"];
      return initial === "root" ? ["connection"] : [initial];
    }
    return initialConnector && initial === "connections"
      ? ["root", "connections", "connector"] : initial === "root" ? ["root"] : ["root", initial];
  });
  const page = pages[pages.length - 1];
  const parentPage = pages[pages.length - 2];
  const [compact, setCompact] = useState(false);
  const [connectorID, setConnectorID] = useState(initialConnector);
  const [permissionCategory, setPermissionCategory] = useState<PermissionCategory>();
  const [modelRole, setModelRole] = useState<PagedModelRole>();
  const [modelAccount, setModelAccount] = useState<{ id: string; name: string }>();
  const [channel, setChannel] = useState<{ id: string; name: string }>();
  const [connectorTab, setConnectorTab] = useState<"catalog" | "authorized">("catalog");
  const [connectorView, setConnectorView] = useState<ConnectorDirectoryView>({ query: "" });
  const title = useRef<HTMLHeadingElement>(null);
  const scroll = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const depth = useRef(pages.length);
  const previousCategory = useRef(connectorView.category);
  const previousPage = useRef(initial);
  const opener = useRef<HTMLElement | null>(null);
  const openingArchive = useRef(false);
  const rootPosition = useRef(0);
  // iOS presents the settings as a `.large` sheet: a gap stays under the status bar and a downward drag closes it.
  const [sheet, setSheet] = useState<HTMLDivElement | null>(null);
  const detents = useDetents(desktop ? null : sheet, { rest: 1, grows: false, locked: false, close: props.close });
  const service = useServiceConnection();
  const root = page === "root";
  const desktopControls = desktop || nativeShell;
  const connectorSearch = connectorView.query.trim().length > 0;
  const inDirectory = page === "connections" && (connectorSearch || Boolean(connectorView.category));
  const canGoBack = pages.length > 1 || inDirectory;

  /** iOS navigation: the new page slides over the old one, and back out again. */
  function turn(kind: "push" | "pop", update: () => void) {
    if (desktop) update();
    else changePage(kind, update);
  }

  function open(next: SettingsTab) {
    if (root) rootPosition.current = scroll.current?.scrollTop ?? 0;
    turn("push", () => setPages((current) => [...current, next]));
  }

  function back() {
    if (page === "connections") {
      if (connectorSearch) {
        setConnectorView({ ...connectorView, query: "" });
        return;
      }
      if (connectorView.category) {
        turn("pop", () => setConnectorView({ query: "" }));
        return;
      }
    }
    if (pages.length > 1) turn("pop", () => setPages((current) => current.slice(0, -1)));
  }

  function openConnector(id: string) {
    setConnectorID(id);
    open("connector");
  }

  useLayoutEffect(() => {
    const previous = previousPage.current;
    if (previous === page) return;
    previousPage.current = page;
    if (desktop) slide(content.current, pages.length > depth.current);
    depth.current = pages.length;
    scroll.current?.scrollTo(0, root ? rootPosition.current : 0);
    const previousSelector = page === "connections" && previous === "connector" && connectorID
      ? `[data-connector-id="${CSS.escape(connectorID)}"]`
      : page === "serviceModels" && previous === "modelRole" && modelRole ? `[data-model-role="${modelRole}"]`
      : page === "runtimes" && previous === "modelAccount" && modelAccount ? `[data-model-account="${CSS.escape(modelAccount.id)}"]`
      : root && previous === "connection" ? "[data-settings-service] button" : `[data-settings-row="${previous}"]`;
    const previousRow = scroll.current?.querySelector<HTMLElement>(previousSelector);
    if (page === "support") previousRow?.scrollIntoView({ block: "nearest" });
    (previousRow ?? title.current)?.focus({ preventScroll: true });
  }, [page, pages.length, root, connectorID, modelAccount, modelRole, desktop]);

  useLayoutEffect(() => {
    if (previousCategory.current === connectorView.category) return;
    if (desktop) slide(content.current, Boolean(connectorView.category));
    previousCategory.current = connectorView.category;
    if (connectorView.category) title.current?.focus({ preventScroll: true });
  }, [connectorView.category, desktop]);

  const pageTitle = desktop && root ? "通用" : page === "channel" ? channel?.name ?? titles.channel
    : page === "modelAccount" ? modelAccount?.name ?? titles.modelAccount
    : page === "modelRole" && modelRole ? modelLabels[modelRole]
    : page === "permissionInventory" && permissionCategory ? permissionLabels[permissionCategory]
    : page === "connections" ? (connectorSearch ? "搜索连接器" : connectorView.category?.title ?? titles.connections)
    : titles[page];
  const backTitle = inDirectory
    ? "返回连接器目录" : `返回${titles[parentPage ?? "root"]}`;

  return (
    <Dialog open onOpenChange={(open) => !open && props.close()}>
      <DialogContent ref={setSheet} motion={desktop} showCloseButton={false} data-transition={desktop ? undefined : "sheet"} data-testid={desktop ? "sprout-desktop-settings" : "sprout-mobile-settings"}
        overlayProps={{ className: cn("bg-black/20", !desktop && "dark:bg-black/45", !desktop && sheetOverlayMotion) }}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
          title.current?.focus({ preventScroll: true });
        }}
        onCloseAutoFocus={(event) => {
          if (openingArchive.current) {
            event.preventDefault();
            return;
          }
          if (!returnFocus && !opener.current?.isConnected) return;
          event.preventDefault();
          if (returnFocus) returnFocus();
          else opener.current?.focus({ preventScroll: true });
        }}
        onEscapeKeyDown={(event) => {
          if (desktopControls ? !canGoBack : root) return;
          event.preventDefault();
          back();
        }}
        className={cn("flex min-h-0 flex-col gap-0 overflow-hidden bg-[#f0f0f2] dark:bg-[#1e1e1e] p-0 text-foreground",
          desktop ? "h-[min(600px,calc(100dvh-48px))] w-[min(800px,calc(100%-32px))] max-w-none flex-row rounded-3xl bg-[#fcfcfc] dark:bg-[#1e1e1e]"
            : cn(detents.className, sheetContentMotion))}>
        <DialogDescription className="sr-only">管理本地服务、模型和助理偏好</DialogDescription>
        {/* Desktop: an 800×600 in-window sheet with the sections listed on the left. */}
        {desktop && <DesktopSettingsNav current={page} open={(next) => setPages([next])} />}
        <div className={desktop ? "flex min-h-0 min-w-0 flex-1 flex-col" : "contents"}>
        <DialogHeader className={cn("relative grid shrink-0 place-items-center border-b border-transparent px-16", desktop ? "h-[60px] items-start pt-[17px]" : "grid-rows-[44px] pt-[var(--bar-inset)] pb-[9px]",
          desktop && !canGoBack && "ps-6",
          root && compact && !desktop && "border-black/6 dark:border-white/12")}>
          {desktopControls ? <>
            {canGoBack && <button type="button" aria-label={backTitle} title={backTitle} onClick={back}
              className={cn(headerControl, "start-4")}>
              <ArrowLeft aria-hidden="true" className="size-3.5 rtl:rotate-180" strokeWidth={2} />
            </button>}
            <button type="button" aria-label="关闭设置" title="关闭设置" onClick={props.close}
              className={cn(headerControl, "end-4")}>
              <X aria-hidden="true" className="size-3.5" strokeWidth={2} />
            </button>
          </> : root
            ? <GlassIcon label="关闭设置" glyph="close" glyphSize={24} action={props.close} className="absolute end-4 bottom-[9px]" />
            : <GlassIcon label={backTitle} icon={ArrowLeft} action={back} className="absolute start-4 bottom-[9px]" />}
          <DialogTitle ref={title} tabIndex={-1}
            className={cn("p-0 text-center text-lg leading-6 font-semibold outline-none", root && !compact && !desktop && "opacity-0",
              desktop && "min-w-0 max-w-full truncate justify-self-start text-start text-xl")}>
            {pageTitle}
          </DialogTitle>
        </DialogHeader>
        <div ref={scroll} onScroll={root ? (event) => setCompact(event.currentTarget.scrollTop >= 38) : undefined}
          className={cn("min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain pb-[max(28px,env(safe-area-inset-bottom))]", desktop ? "px-6 pt-1.5" : "px-5 pt-[11px]")}>
          <div ref={content} data-desktop-settings={desktopControls || undefined} className={cn("mx-auto flex flex-col", desktop ? "max-w-none gap-6" : "max-w-[540px] gap-5")}>
            {root && (
              desktop ? <NativeGeneralSettings /> : <>
                <p aria-hidden="true" className="text-3xl leading-9 font-bold tracking-tight">设置</p>
                <div data-settings-service>
                  <ServiceConnectionSummary connection={service} model={props.models[0]} configure={() => open("connection")} />
                </div>
                <nav aria-label="设置分类" className="flex flex-col gap-5">
                  {groups.map((group) => (
                    <div key={group[0].id} className="overflow-hidden settings-panel settings-list rounded-2xl bg-card px-4">
                      {group.map(({ id, icon: Icon }) => (
                        <button key={id} data-settings-row={id} type="button" onClick={() => open(id)}
                          className={groupRow}>
                          <Icon aria-hidden="true" className="size-[22px] shrink-0" strokeWidth={1.65} />
                          <span className="min-w-0 flex-1 wrap-anywhere">{titles[id]}</span>
                          <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground rtl:rotate-180" strokeWidth={1.65} />
                        </button>
                      ))}
                      {group === groups[2] && <button type="button" onClick={openIssues} className={groupRow}>
                        <CircleAlert aria-hidden="true" className="size-[22px] shrink-0" strokeWidth={1.65} />
                        <span className="min-w-0 flex-1 wrap-anywhere">报告问题</span>
                        <ArrowUpRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" strokeWidth={1.65} />
                      </button>}
                    </div>
                  ))}
                </nav>
              </>
            )}
            {page === "files" && <NativePermissionSettings page={page} />}
            {page === "connection" && (
              <>
                <ServiceConnectionDetails connection={service} desktop={desktopControls} done={desktopControls ? undefined : back} />
                <ServiceUpdate ready={service.status === "ready"} />
                {desktopControls && <MacUpdate />}
                <ServiceModelLinks model={props.models[0]} ready={service.status === "ready"} open={open} />
              </>
            )}
            {isModelPage(page) && <ModelPages page={page} account={modelAccount?.id} role={modelRole} open={open} close={back}
              openRole={(role) => { setModelRole(role); open("modelRole"); }}
              openAccount={(account) => { setModelAccount(account); open("modelAccount"); }}
              streamConnected={props.conversationConnected} serviceStatus={service.status} onSnapshot={props.applyServiceModels} />}
            {(page === "connections" || (page === "connector" && parentPage === "connections")) && (
              <div hidden={page === "connector"}>
                <ConnectorSettings serviceStatus={service.status} streamConnected={props.conversationConnected}
                  tab={connectorTab} selectTab={setConnectorTab} view={connectorView} open={openConnector} assistant={props.identity.name}
                  onChangeView={(next) => next.category && !connectorView.category ? turn("push", () => setConnectorView(next)) : setConnectorView(next)} />
              </div>
            )}
            {(page === "permissions" || page === "permissionInventory") && <PermissionSettings category={page === "permissionInventory" ? permissionCategory : undefined}
              sessionID={props.session?.id}
              openCategory={(category) => { setPermissionCategory(category); open("permissionInventory"); }}
              openConnector={openConnector} connectorUpdates={service.status === "ready"} />}
            {page === "connector" && connectorID && <ConnectorDetails key={connectorID} assistant={props.identity.name} id={connectorID} serviceStatus={service.status} streamConnected={props.conversationConnected} />}
            {(page === "channels" || page === "channel") && (
              <MessageChannels key={page === "channel" ? `channel:${channel?.id}` : "channels"}
                channelID={page === "channel" ? channel?.id : undefined} serviceStatus={service.status} onOpen={(item) => {
                  setChannel(item);
                  open("channel");
                }} />
            )}
            {page === "model" && <ModelSettings {...props} />}
            {page === "followups" && <NotificationSettings ready={service.status === "ready"} />}
            {page === "traffic" && openArchived && (
              <button type="button" onClick={() => {
                openingArchive.current = true;
                openArchived();
              }} className="flex min-h-(--spacing-row) w-full items-center justify-between gap-3 settings-panel rounded-2xl bg-card px-[19px] py-2 text-start text-lg hover:bg-muted focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring">
                <span>归档的聊天</span>
                <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground rtl:rotate-180" strokeWidth={1.65} />
              </button>
            )}
            {page === "traffic" && <AssistantResetSection ready={service.status === "ready"} />}
            {page === "support" && <HelpSettings onService={() => open("connection")} />}
            {page === "skills" && <div className="settings-panel rounded-2xl bg-card pt-3"><Skills serviceStatus={service.status} sessionID={props.session?.id} /></div>}
            {page === "browser" && <BrowserSettings ready={service.status === "ready"} />}
            {page === "appearance" && <SettingsAppearance desktop={desktop} identity={props.identity} update={props.updateIdentity} openSkins={() => open("skins")} ready={service.status === "ready"} />}
            {page === "skins" && <SettingsSkins name={props.identity.name} ready={service.status === "ready"} desktop={desktop} />}
            {page === "persona" && <AppearanceForm identity={props.identity} update={props.updateIdentity}
              personaOnly onSaved={props.close} />}
            {page === "voice" && <VoicePage serviceStatus={service.status} serviceAddress={service.address} />}
            {unavailable[page] && <SettingsNotice>{unavailable[page]}</SettingsNotice>}
          </div>
        </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function ModelSettings({ modelOverride, models, selectModel }: Pick<SettingsProps, "modelOverride" | "models" | "selectModel">) {
  const options = [{ value: "", label: `跟随服务默认 · ${models[0]}` }, ...models.map((id) => ({ value: `model:${id}`, label: id }))];
  return (
    <section className="settings-panel rounded-2xl bg-card p-[18px]">
      <h2 className="mb-2 text-base font-semibold">当前对话模型</h2>
      {models.length === 0 ? <p className="text-base text-muted-foreground">服务端尚未配置模型。</p> : (
        <RadioGroup.Root aria-label="当前对话模型" value={modelOverride ? `model:${modelOverride}` : ""}
          onValueChange={(value) => selectModel(value.slice("model:".length))} className="flex flex-col">
          {options.map(({ value, label }) => (
            <RadioGroup.Item key={value} value={value}
              className="flex min-h-11 items-center justify-between gap-3 border-b border-border py-2 text-start text-base last:border-0 focus-visible:rounded-lg focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring">
              <span className="min-w-0 flex-1 wrap-anywhere">{label}</span>
              <RadioGroup.Indicator asChild><Check aria-hidden="true" className="size-5 shrink-0" /></RadioGroup.Indicator>
            </RadioGroup.Item>
          ))}
        </RadioGroup.Root>
      )}
    </section>
  );
}

const helpText = "text-muted-foreground";

function HelpSettings({ onService }: { onService: () => void }) {
  return (
    <article className="flex flex-col gap-5 settings-panel rounded-2xl bg-card p-[18px] text-base leading-6">
      <section className="flex flex-col gap-2">
        <h2 className="text-base font-semibold">安装和更新</h2>
        <p className={helpText}>Sprout 服务可以装在 Apple 芯片的 Mac 或 x86_64 的 Linux 电脑上。更新时，在「服务配置」里检查，或在这台电脑上运行 <code>sprout update</code>。</p>
        <Button asChild variant="secondary" className="self-start"><a href={`${repository}#readme`} target="_blank" rel="noopener noreferrer">查看安装说明</a></Button>
      </section>
      <section className="flex flex-col gap-2">
        <h2 className="text-base font-semibold">开始使用</h2>
        <p className={helpText}>打开「服务配置」里的「模型配置」，添加模型提供商，就可以开始对话。</p>
        <Button type="button" variant="secondary" className="self-start" data-settings-row="connection" onClick={onService}>打开服务配置</Button>
      </section>
      <section className="flex flex-col gap-2">
        <h2 className="text-base font-semibold">连接手机</h2>
        <p className={helpText}>让手机和运行服务的电脑连接同一个可信局域网。把 <code>config.yaml</code> 里的 <code>listen</code> 设为电脑的局域网地址和端口，例如 <code>192.168.1.10:8780</code>，运行 <code>sprout restart</code>，再在手机上填写这个地址。</p>
      </section>
      <section className="flex flex-col gap-2">
        <h2 className="text-base font-semibold">排查问题</h2>
        <p className={helpText}>在运行服务的电脑上执行以下命令：</p>
        <ul className={cn("flex flex-col gap-1", helpText)}>
          <li><code>sprout status</code>：查看服务是否在运行</li>
          <li><code>sprout doctor</code>：检查配置和数据库</li>
          <li><code>sprout logs</code>：查看日志</li>
        </ul>
        <p className={helpText}>仍未解决时，可以在 GitHub 上报告问题。内容会公开显示，请先去掉密钥和个人信息。</p>
        <Button type="button" variant="secondary" className="self-start" onClick={openIssues}>报告问题</Button>
      </section>
    </article>
  );
}

function SettingsNotice({ children }: { children: string }) {
  return (
    <div className="flex items-start gap-3 settings-panel rounded-2xl bg-card p-[18px] text-base leading-6 text-muted-foreground">
      <p className="min-w-0 wrap-anywhere">{children}</p>
    </div>
  );
}
