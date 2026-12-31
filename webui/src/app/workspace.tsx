import { useLayoutEffect, useRef, useState } from "react";
import type { ComponentProps, ReactNode } from "react";
import type { AssistantStatus, Identity, ServiceModelSettings, Session, Task } from "@/client/api";
import { Chat } from "@/features/chat/chat";
import type { ChatStart } from "@/features/chat/chat";
import type { ChatDraftSeed } from "@/features/chat/submission";
import type { useConversation } from "@/features/chat/use-conversation";
import type { LocateTarget } from "@/features/chat/use-message-locator";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { assistantAvatarPrompt, assistantRenamePrompt } from "@/features/identity/appearance-menu";
import type { UpdateIdentity } from "@/features/identity/use-identity";
import { CallHero, heroHeight } from "@/features/voice/call-chrome";
import type { HeaderVoiceCall } from "@/features/voice/call-chrome";
import { phoneQuery } from "@/lib/phone";
import { ActivityPanel } from "./activity-panel";
import type { Panel } from "./chrome";
import { useViewport } from "./use-viewport";
import type { Utility } from "./utility-dialog";

/** The chat pane and, beside it, the assistant panel. */
export function Workspace({ session, canCompose, discussGoal, executeIdea, composerDrafts, editScheduledTask, openChat, inventoryRevision, conversation, recovery, panel, panelOpen, selectPanel, closePanel, modelOverride, models, applyServiceModels, identity, updateIdentity, assistantStatus, chatStart, consumeChatStart, startSideChat, sideChat, incomingDraft, consumeDraft, openApp, connect, openFiles, remember, setUtility, header, locateTarget, onLocateSettled, voice, onCallHeroSettled, onSent }: {
  session?: Session;
  canCompose: boolean;
  discussGoal?: ComponentProps<typeof Chat>["onGoalConversation"];
  executeIdea?: ComponentProps<typeof Chat>["executeIdea"];
  composerDrafts: ComponentProps<typeof Chat>["composerDrafts"];
  editScheduledTask: (task: Task) => boolean;
  openChat: (id: string) => boolean;
  inventoryRevision: number;
  conversation: ReturnType<typeof useConversation>;
  recovery: ReturnType<typeof useConnectionRecovery>;
  panel: Panel;
  panelOpen: boolean;
  selectPanel: (panel: Panel) => void;
  closePanel: () => void;
  modelOverride?: string;
  models: string[];
  applyServiceModels?: (snapshot: ServiceModelSettings) => void;
  identity: Identity;
  updateIdentity: UpdateIdentity;
  assistantStatus?: AssistantStatus;
  chatStart?: ChatStart;
  consumeChatStart: (id: string) => void;
  startSideChat?: ComponentProps<typeof Chat>["startSideChat"];
  sideChat: boolean;
  incomingDraft?: ChatDraftSeed;
  consumeDraft: () => void;
  openApp: (id: string) => void;
  connect: (id?: string) => void;
  openFiles: () => void;
  remember: (session: Session, adopt?: boolean, composerClosed?: boolean) => void;
  setUtility: (kind: Utility, message?: string) => void;
  header: ReactNode;
  locateTarget?: LocateTarget;
  onLocateSettled?: (id: number) => void;
  /** The desktop header's voice call: its enlarged portrait spans this pane and the transcript moves below it. */
  voice?: HeaderVoiceCall;
  onCallHeroSettled?: (up: boolean) => void;
  onSent?: () => void;
}) {
  const [draftSeed, setDraftSeed] = useState<ChatDraftSeed>();
  const mobile = useViewport(phoneQuery);
  const pane = useRef<HTMLElement>(null);
  const [paneSize, setPaneSize] = useState({ width: 0, height: 0 });
  useLayoutEffect(() => {
    const element = pane.current;
    if (!element || !voice) return;
    const measure = () => setPaneSize((previous) => previous.width === element.clientWidth && previous.height === element.clientHeight
      ? previous : { width: element.clientWidth, height: element.clientHeight });
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [voice]);
  const heroInset = voice?.open && voice.expanded ? `${heroHeight(paneSize.width, paneSize.height) + 10}px` : undefined;
  return (
    <div className="relative flex min-h-0 min-w-0 flex-1">
      <main ref={pane} className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
        {voice && <div className="pointer-events-none absolute inset-0 z-[15]">
          <CallHero shown={voice.open && voice.expanded} avatar={identity.avatar} width={paneSize.width} height={paneSize.height}
            diameter={170} speaking={voice.speaking === "assistant"} onSettled={(up) => onCallHeroSettled?.(up)} />
          {voice.toast}
        </div>}
        <div aria-hidden="true" className="pointer-events-none absolute inset-x-0 top-0 z-10 h-28 bg-linear-to-b from-[#fcfcfc] dark:from-[#171717] via-[#fcfcfc] dark:via-[#171717] to-[#fcfcfc]/0 dark:to-[#171717]/0" />
        {header}
        <Chat session={session} conversation={conversation} canCompose={canCompose} recovery={recovery} modelOverride={modelOverride} hasTextModel={models.length > 0} onModelsUpdated={applyServiceModels} identity={identity} onGoalConversation={discussGoal} executeIdea={executeIdea}
          composerDrafts={composerDrafts} inventoryRevision={inventoryRevision}
          draftSeed={incomingDraft ?? draftSeed} onDraftSeedConsumed={() => { consumeDraft(); setDraftSeed(undefined); }}
          chatStart={chatStart} onChatStartConsumed={consumeChatStart}
          startSideChat={startSideChat} sideChat={sideChat}
          onOpenApp={openApp}
          onOpenConnectorSettings={connect}
          onActivity={remember} onAttach={() => setUtility("attach")} onSent={onSent} onNotice={(message) => setUtility("dictate", message)}
          voiceCallActive={Boolean(voice?.open)} headerInset={heroInset}
          locateTarget={locateTarget} onLocateSettled={onLocateSettled} />
      </main>
      {panelOpen && <ActivityPanel panel={panel} select={selectPanel} close={closePanel} mobile={mobile} session={session} conversation={conversation} recovery={recovery} connect={connect} openFiles={openFiles} identity={identity} updateIdentity={updateIdentity} assistantStatus={assistantStatus}
        chooseAvatar={() => setDraftSeed({ text: assistantAvatarPrompt, focus: true })}
        editName={() => setDraftSeed({ text: assistantRenamePrompt, focus: true })}
        editTask={editScheduledTask} openChat={openChat} />}
    </div>
  );
}
