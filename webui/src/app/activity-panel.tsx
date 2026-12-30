import { FileText, Leaf, Plug } from "@/components/ui/icons";
import { Skills } from "@/features/skills/skills";
import { Tasks } from "@/features/tasks/tasks";
import type { useConversation } from "@/features/chat/use-conversation";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { desktopTip } from "@/components/ui/desktop-menu";
import { Tooltip } from "radix-ui";
import { KeptPane, useKeptPanes } from "@/components/ui/kept-panes";
import type { AssistantStatus, Identity, Session, Task } from "@/client/api";
import { ApprovalsPanel } from "@/features/approvals/approvals";
import { MailboxPanel } from "@/features/mailbox/mailbox";
import { BrowserTasks } from "@/features/browser/browser-tasks";
import { AppearanceMenu } from "@/features/identity/appearance-menu";
import { AvatarPortrait } from "@/features/identity/portrait";
import { AvatarStage } from "@/features/identity/avatar-host";
import { AssistantActivity } from "@/features/identity/assistant-activity";
import { PersonaDocuments } from "@/features/identity/persona-documents";
import type { UpdateIdentity } from "@/features/identity/use-identity";
import { useShowsAvatar } from "@/lib/browser-theme";
import { cn } from "@/lib/utils";
import type { Panel } from "./chrome";
import { ConnectionLabel } from "@/components/ui/feedback";

// Same pages as the iOS assistant panel, with its icons (list, shield, fingerprint; a monitor for the
// browser page). The desktop 身份 page only has the name card and the two covers; the narrow web layout
// keeps skills, files, connectors and appearance there because it has no rail or settings to reach them.
const tabs = [
  { id: "activity", label: "活动", icon: "listBullet" },
  { id: "approvals", label: "审批记录", icon: "shieldCheck" },
  { id: "browser", label: "浏览器", icon: "monitor" },
  { id: "identity", label: "助理", icon: "fingerprint" },
  { id: "mailbox", label: "邮箱", icon: undefined },
] as const;

export function ActivityPanel({ panel, select, close, mobile, session, conversation, recovery, connect, openFiles, identity, updateIdentity, assistantStatus, chooseAvatar, editName, editTask, openChat }: {
  panel: Panel;
  select: (panel: Panel) => void;
  close: () => void;
  mobile: boolean;
  session?: Session;
  conversation: ReturnType<typeof useConversation>;
  recovery: ReturnType<typeof useConnectionRecovery>;
  connect: () => void;
  openFiles: () => void;
  identity: Identity;
  updateIdentity: UpdateIdentity;
  assistantStatus?: AssistantStatus;
  chooseAvatar: () => void;
  editName: () => void;
  editTask: (task: Task) => void;
  openChat: (id: string) => boolean;
}) {
  const activeTab = panel === "skills" ? "identity" : panel;
  // Segments switch at once; each page mounts on first visit and keeps its state (R5-UI-09).
  const panes = useKeptPanes<Panel>(panel, "");
  const showsAvatar = useShowsAvatar();
  const menu = <AppearanceMenu desktop className={showsAvatar ? "absolute -end-[3px] -bottom-[3px]" : "absolute start-full ms-2"} chooseAvatar={chooseAvatar} editName={editName} />;
  const portrait = <AvatarStage id="panel" variant="panel" className="size-32 max-[639px]:size-24"
    fallback={<AvatarPortrait avatar={identity.avatar} status={assistantStatus?.status} workKind={assistantStatus?.workKind} className="size-32 max-[639px]:size-24" />} />;
  return (
    <aside data-testid="sprout-activity" aria-label="状态面板" className="absolute inset-y-0 end-0 z-30 flex w-full min-w-0 flex-col overflow-hidden border-s border-black/10 dark:border-white/14 bg-[#fcfcfc] dark:bg-[#171717] sm:w-[360px] min-[960px]:relative min-[960px]:inset-auto min-[960px]:shrink-0">
      <div className="absolute end-3 top-0 z-10 flex h-[60px] items-center gap-1">
        <Button type="button" aria-label="关闭状态面板" title="关闭状态面板" variant="quiet" size="icon" className="size-9" onClick={close}>
          <Glyph name="close" size={22} />
        </Button>
      </div>
      <div className={cn("flex shrink-0 flex-col items-center px-4", showsAvatar ? "min-h-[302px] pt-[70px] pb-11 max-[639px]:min-h-[208px] max-[639px]:pt-7 max-[639px]:pb-6" : "pt-4 pb-5")}>
        {showsAvatar ? <><div className="relative">
          {recovery.phase ? <Button type="button" aria-label="重试连接" variant="quiet" size="icon" onClick={recovery.retry} className="size-auto rounded-full p-0 [&_svg]:size-2/5!">{portrait}</Button> : (
            <>{portrait}{menu}</>
          )}
        </div>
        <h2 className="mt-2 max-w-full truncate text-[22px] leading-7 font-medium">{identity.name}</h2></>
          // The name moves up to the row of the close button, with the edit menu next to it.
          : <div className="relative flex max-w-[calc(100%-120px)] items-center"><h2 className="truncate text-[22px] leading-7 font-medium">{identity.name}</h2>{menu}</div>}
        {recovery.phase ? <ConnectionLabel panel phase={recovery.phase} retry={showsAvatar ? undefined : recovery.retry} /> : (
          // One line, as on iOS: what the assistant is doing while it works, the connection only when it is idle.
          session && assistantStatus && assistantStatus.status !== "online"
            ? <AssistantActivity snapshot={assistantStatus} messages={conversation.messages} className="mt-0.5 text-center text-[13px] leading-5 text-stone-600 dark:text-[#adadad]" />
            : <p className="mt-0.5 flex items-center gap-1 text-[15px] leading-[22px] text-[#686a6d] dark:text-[#adadad]" role="status">
              {/* Desktop: the filled check, green while connected and the same check in grey otherwise. */}
              <DesktopIcon name="circleCheckFilled" size={16} className={cn("-ms-px", session && conversation.connected ? "text-[#467f20] dark:text-[#7cc04f]" : "text-[#a5a6a8] dark:text-[#6c6c6e]")} />
              {session ? conversation.connected ? "已连接" : "正在连接" : "本机助理"}
            </p>
        )}
      </div>
      <nav aria-label="面板分类" className="mx-4 mb-2 grid h-9 shrink-0 grid-cols-5 rounded-full bg-[#f3f4f5] dark:bg-[#2c2c2e] p-1">
        <Tooltip.Provider delayDuration={0} skipDelayDuration={0}>{tabs.map(({ id, label, icon }) => <Tooltip.Root key={id}>
          <Tooltip.Trigger asChild>
            <Button type="button" aria-label={label} aria-pressed={activeTab === id}
              variant="quiet" className={cn("relative h-7! min-w-0 rounded-2xl ps-1.5 pe-1.5",
                activeTab === id ? "bg-white hover:bg-white dark:bg-[#262626] dark:hover:bg-[#262626] text-[#111112] dark:text-[#f4f4f4] shadow-[0_2px_8px_#11111214]" : "text-[#656669] hover:bg-transparent hover:text-[#111112] dark:text-[#a5a6a8] dark:hover:text-[#f4f4f4]")}
              onClick={() => select(id)}>
              {icon ? <DesktopIcon name={icon} size={17} /> : <Glyph name="mail" size={20} />}
            </Button>
          </Tooltip.Trigger>
          <Tooltip.Portal><Tooltip.Content side="bottom" sideOffset={8} collisionPadding={8} className={desktopTip}>{label}</Tooltip.Content></Tooltip.Portal>
        </Tooltip.Root>)}</Tooltip.Provider>
      </nav>
      <div className="relative flex min-h-0 flex-1 flex-col" aria-busy={panes.pending || undefined}>
        {panes.visited.map((id) => <KeptPane key={`${panes.scope}:${id}`} active={id === panes.shown} label={id === "skills" ? "技能" : tabs.find((item) => item.id === id)!.label}
          className="flex flex-col">
        {id === "activity" && (session
          ? <Tasks sessionID={session.id} edit={editTask} paused={Boolean(recovery.phase)} />
          : <Empty title="活动" working="打开会话后可查看工作和提醒。" />)}
        {id === "approvals" && <div className="px-4 pt-2 pb-6"><ApprovalsPanel sessionID={session?.id} openChat={openChat} /></div>}
        {id === "mailbox" && <div className="px-4 pt-2 pb-6"><MailboxPanel avatar={identity.avatar} /></div>}
        {id === "browser" && <BrowserTasks desktop sessionID={session?.id} foregroundWork={Boolean(assistantStatus && assistantStatus.status !== "online")} />}
        {id === "identity" && (
          <div className="flex flex-col gap-4 px-4 pt-2 pb-6">
            <PersonaDocuments desktop identity={identity} updateIdentity={updateIdentity} connectionPaused={Boolean(recovery.phase)} />
            {mobile && <>
            <div className="flex flex-wrap gap-2">
              <Button type="button" variant="secondary" size="sm" onClick={() => select("skills")}><Leaf aria-hidden="true" /> 技能</Button>
              <Button type="button" variant="secondary" size="sm" onClick={openFiles}><FileText aria-hidden="true" /> 文件</Button>
              <Button type="button" variant="secondary" size="sm" onClick={connect}><Plug aria-hidden="true" /> 连接器</Button>
            </div>
            </>}
          </div>
        )}
        {id === "skills" && <Skills key={session?.id} sessionID={session?.id} />}
        </KeptPane>)}
      </div>
    </aside>
  );
}

function Empty({ title, working }: { title: string; working: string }) {
  return (
    <div className="flex flex-col items-start gap-2 px-4 pt-2 pb-4">
      <h3 className="text-[16px] leading-[22px] font-medium">{title}</h3>
      <p className="text-[13px] leading-[18px] text-[#00040996] dark:text-[#adadad]">{working}</p>
    </div>
  );
}
