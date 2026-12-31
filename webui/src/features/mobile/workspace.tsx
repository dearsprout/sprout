import { useAvailableUpdate } from "@/features/settings/update-status";
import { ChevronLeft } from "@/components/ui/icons";
import { Popover } from "radix-ui";
import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { CSSProperties, ReactNode } from "react";
import type { AssistantStatus, FeedPost, GoalCategory, GoalIntent, IdeaSelection, Identity, OwnedGoal, Session, SessionCreation, Task } from "@/client/api";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { pressMenuPanel } from "@/components/ui/press-menu";
import { tapHaptic } from "@/lib/haptics";
import { canvasColor, useCanvasCover } from "@/lib/canvas";
import { AlertCard } from "@/components/ui/alert-card";
import { ConnectionFeedback } from "@/components/ui/feedback";
import { Chat } from "@/features/chat/chat";
import type { ChatStart } from "@/features/chat/chat";
import type { ChatDraftSeed } from "@/features/chat/submission";
import type { LocateTarget } from "@/features/chat/use-message-locator";
import { returnToReading } from "@/features/chat/use-transcript-scroll";
import type { useConversation } from "@/features/chat/use-conversation";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { Goals } from "@/features/goals/goals";
import { GoalOptions } from "@/features/goals/goal-options";
import type { GoalView } from "@/features/goals/goal-options";
import { assistantAvatarPrompt, assistantRenamePrompt } from "@/features/identity/appearance-menu";
import { AssistantActivity } from "@/features/identity/assistant-activity";
import { AvatarPortrait } from "@/features/identity/portrait";
import { portraitSizeMetrics, useHeaderPortraitSize, usePortraitPlacement } from "@/lib/browser-theme";
import { term } from "@/lib/skin-theme";
import type { UpdateIdentity } from "@/features/identity/use-identity";
import { ResourceLibrary, ResourceLibraryOptions, useResourceLibrary } from "@/features/library/resources";
import { SystemFiles } from "@/features/library/system-files";
import { FileDetail } from "@/features/library/file-detail";
import { changePage } from "@/lib/page-transition";
import { cn } from "@/lib/utils";
import { FeedSkeleton, IdeasSkeleton } from "@/components/ui/skeleton";
import { MobileHeader, MobileTabs, tabBarDock } from "./chrome";
import type { MobileTab } from "./chrome";
import { MobileDrawer } from "./drawer";
import { lastProfileTab, MobileProfile } from "./panels";
import type { ProfileTab } from "./panels";
import type { SettingsTab } from "@/features/settings/settings";
import { SettingsScreen } from "@/features/settings/settings-screen";
import type { SideChatManagement } from "@/features/sessions/lifecycle";
import type { SidebarSearch } from "@/features/sessions/search-results";
import { useDrawerDrag } from "./use-drawer-drag";
import { useTabLayout } from "./use-tab-layout";
import type { AnsweredCall } from "@/features/voice/incoming-call";
import { heroHeight, useHeaderVoiceCall, useViewportSize } from "@/features/voice/call-chrome";
import { AppStage, AppTabBar } from "@/features/apps/app-frame-shell";
import { knownAppKind } from "@/features/apps/app-menu";
import { useLibraryOnlyApps } from "@/features/apps/library-only";
import { appActionGlyph, appActions, appActionTitle, useAppActions } from "@/features/apps/app-actions";
import { AppActionSheet } from "@/features/apps/app-action-sheet";
import type { SheetAction } from "@/features/apps/app-action-sheet";
import { FeedPromptPanel, feedPromptReveal } from "@/features/feed/feed-prompt";
import type { FeedTools } from "@/features/feed/feed";
import { useCallSetup } from "@/features/onboarding/call-setup";
import { cornerSlots, slotApp, slotTab } from "./tab-layout";
import type { BuiltInTab, TabSlot } from "./tab-layout";

// Choices that rebuild the workspace (it is keyed by the selection) and must survive the rebuild.
const workspaceHandoff: { tab?: MobileTab; appReturn?: MobileTab; chatReturn?: string } = {};

const Ideas = lazy(() => import("@/features/ideas/ideas").then(({ Ideas }) => ({ default: Ideas })));
const Feed = lazy(() => import("@/features/feed/feed").then(({ Feed }) => ({ default: Feed })));

export function MobileWorkspace({ outgoingCall, answeredCall, callJoined, session, mainChat, sessions, sessionsReady, inventoryRevision, goalView, canCompose, composerDrafts, editScheduledTask, openChat, showsCall, canCall, voiceAvailable, sideOptions, primaryFeedback, conversation, recovery, modelOverride, models, applyServiceModels, error, reconnect, selectSession, refreshSessions, selectModel, create, remember, identity, updateIdentity, assistantStatus, startGoal, startIdea, executeIdea, chatStart, consumeChatStart, startSideChat, management, returnToMainChat, sideChat, incomingDraft, consumeDraft, discussPost, discussGoal, openApp, dynamicApp, archive, sidebarSearch, locateTarget, onLocateSettled, drawerHandoff, prefillMainChat, openAppChat }: {
  session?: Session;
  mainChat?: Session;
  sessions: Session[];
  sessionsReady: boolean;
  inventoryRevision: number;
  goalView: GoalView;
  canCompose: boolean;
  composerDrafts: React.ComponentProps<typeof Chat>["composerDrafts"];
  editScheduledTask: (task: Task) => boolean;
  openChat: (id: string) => boolean;
  /** A call the user accepted; it opens on its chat, whatever covered it. */
  outgoingCall?: string;
  answeredCall?: AnsweredCall;
  callJoined: () => void;
  showsCall: boolean;
  canCall: boolean;
  /** The service can take calls; otherwise the button opens the model choices. */
  voiceAvailable: boolean;
  sideOptions?: ReactNode;
  primaryFeedback?: ReactNode;
  conversation: ReturnType<typeof useConversation>;
  recovery: ReturnType<typeof useConnectionRecovery>;
  modelOverride?: string;
  models: string[];
  applyServiceModels: React.ComponentProps<typeof SettingsScreen>["applyServiceModels"];
  error: string;
  reconnect: () => void;
  identity: Identity;
  assistantStatus?: AssistantStatus;
  startGoal: (category: GoalCategory, text: string) => void;
  startIdea: (text: string) => void;
  executeIdea: (id: string, selection: IdeaSelection, requestID: string) => Promise<void>;
  chatStart?: ChatStart;
  consumeChatStart: (id: string) => void;
  startSideChat?: React.ComponentProps<typeof Chat>["startSideChat"];
  management?: SideChatManagement;
  returnToMainChat: () => void;
  sideChat: boolean;
  incomingDraft?: ChatDraftSeed;
  consumeDraft: () => void;
  discussPost: (post: FeedPost) => void;
  discussGoal?: (goal: OwnedGoal, intent?: GoalIntent) => void;
  openApp: (id: string) => void;
  /** A dynamic or static app shown in the workspace with the shared app top bar (R5-UI-11). */
  dynamicApp?: { id: string; kind: "dynamic" | "static"; content: ReactNode };
  updateIdentity: UpdateIdentity;
  selectSession: (id: string) => void;
  refreshSessions: () => Promise<void>;
  selectModel: (model: string) => void;
  create: (input: SessionCreation) => void;
  remember: (session: Session, adopt?: boolean) => void;
  archive: (back: () => void) => ReactNode;
  sidebarSearch: SidebarSearch;
  locateTarget?: LocateTarget;
  onLocateSettled?: (id: number) => void;
  /** Set while a drawer choice rebuilds this workspace, so the new one closes the drawer with motion. */
  drawerHandoff: { current: boolean };
  /** Opens the main chat with a prefilled, focused draft. Undefined until the main chat can be used. */
  prefillMainChat?: (text: string) => void;
  /** Opens an app's conversation instead of the app itself. */
  openAppChat: (id: string) => void;
}) {
  const library = useResourceLibrary();
  const [tab, setTab] = useState<MobileTab>(() => workspaceHandoff.tab ?? "chat");
  // An app opened from the resource library returns there and keeps the tab bar, like iOS; one opened from a card
  // in the chat returns to that chat without it.
  const [appReturn, setAppReturn] = useState<MobileTab | undefined>(() => workspaceHandoff.appReturn);
  useEffect(() => {
    workspaceHandoff.tab = undefined;
    workspaceHandoff.appReturn = undefined;
    workspaceHandoff.chatReturn = undefined;
  }, []);
  // The conversation whose card opened this app.
  const [chatReturn, setChatReturn] = useState<string | undefined>(() => workspaceHandoff.chatReturn);
  const [drawer, setDrawer] = useState(() => drawerHandoff.current);
  const handedOff = useRef(drawer);
  const drawerPanel = useRef<HTMLElement>(null);
  const drawerOpener = useRef<HTMLElement>(null);
  const [more, setMore] = useState(false);
  // The feed prompt: the page slides down and dims, revealing the dark editor behind it.
  const [prompt, setPrompt] = useState<{ open: boolean; reveal: number }>();
  const [promptRevision, setPromptRevision] = useState(0);
  const feedTools = useRef<FeedTools>({});
  const promptTimer = useRef<number>(undefined);
  const [profile, setProfile] = useState<ProfileTab>();
  const [settings, setSettings] = useState<SettingsTab>();
  const [initialConnector, setInitialConnector] = useState<string>();
  const [archivedOpen, setArchivedOpen] = useState(false);
  const [shareNotice, setShareNotice] = useState(false);
  const [focused, setFocused] = useState(false);
  const [stickersOpen, setStickersOpen] = useState(false);
  const shell = useRef<HTMLDivElement>(null);
  const { server: serverUpdate } = useAvailableUpdate(sessionsReady && !error);
  const tabLayout = useTabLayout(sessions, sessionsReady && !error);
  // An app in the tab bar keeps the bar visible; one opened from the sidebar hides it, like iOS.
  const appSlot = tab === "chat" && session?.kind === "app" && tabLayout.slots.includes(`app:${session.id}`)
    ? `app:${session.id}` as TabSlot : undefined;
  const displayedApp = tab === "chat" ? dynamicApp : undefined;
  const backTo = appReturn && displayedApp && !appSlot ? appReturn : undefined;
  const activeSlot: TabSlot | undefined = appSlot ?? (backTo ? `tab:${backTo}`
    : tab === "chat" && session?.kind === "app" ? undefined : `tab:${tab}`);
  // The stickers take the keyboard's place, so the page treats them alike.
  const typing = useMobileKeyboard(shell, tab === "chat" && !displayedApp && focused);
  const keyboard = typing || stickersOpen;
  const showsTabs = !keyboard && (!displayedApp || Boolean(appSlot || (backTo && backTo !== "chat")));
  // The black editor behind the page reaches up behind the status bar.
  useCanvasCover(prompt?.open && tab === "feed" ? "#000000" : undefined);
  // The sidebar over an app brings the app's own background back.
  useCanvasCover(drawer && displayedApp ? canvasColor : undefined);
  const [draftSeed, setDraftSeed] = useState<ChatDraftSeed>();
  const profileTrigger = useRef<HTMLButtonElement>(null);
  const showActivity = Boolean(!recovery.phase && session && assistantStatus && assistantStatus.status !== "online");
  const portraitSize = useHeaderPortraitSize();
  const corner = usePortraitPlacement() === "corner";
  const portraitMetrics = portraitSizeMetrics(portraitSize);
  const completedGoals = tab === "goals" && goalView.completed;
  const contentInset = completedGoals ? "pt-[calc(var(--top-inset)+64px)]"
    : "pt-[calc(var(--top-inset)+var(--page-header-inset))]";

  // The chat's voice call lives in the header (iOS): ending it when the chat changes or is archived.
  const callSetup = useCallSetup(applyServiceModels);
  const voice = useHeaderVoiceCall(showsCall && session && !session.archived ? session.id : undefined,
    { available: voiceAvailable, prepare: callSetup.prepare, answered: answeredCall, outgoing: outgoingCall, allowed: canCall, joined: callJoined });
  useEffect(() => {
    if (!answeredCall && outgoingCall === undefined) return;
    setProfile(undefined);
    setSettings(undefined);
    navigate("chat");
    // Runs once for each accepted call.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [answeredCall, outgoingCall]);
  const viewport = useViewportSize();
  const voiceHero = tab === "chat" && voice.open && voice.expanded ? heroHeight(viewport.width, viewport.height) : undefined;

  useEffect(() => {
    if (!drawer && !more) return;
    function dismiss(event: KeyboardEvent) {
      if (event.key === "Escape" && !event.defaultPrevented) {
        setDrawer(false);
        setMore(false);
      }
    }
    document.addEventListener("keydown", dismiss);
    return () => document.removeEventListener("keydown", dismiss);
  }, [drawer, more]);

  useEffect(() => {
    if (!handedOff.current) return;
    handedOff.current = false;
    drawerHandoff.current = false;
    // Paint the open drawer once, then close it with the usual motion.
    requestAnimationFrame(() => requestAnimationFrame(() => setDrawer(false)));
  }, [drawerHandoff]);

  const wasOpen = useRef(drawer);
  useEffect(() => {
    if (wasOpen.current === drawer) return;
    wasOpen.current = drawer;
    const active = document.activeElement;
    if (drawer) {
      sidebarSearch.search.refresh();
      // The page behind becomes inert; keep keyboard focus inside the drawer.
      if (!drawerPanel.current?.contains(active)) drawerPanel.current?.focus({ preventScroll: true });
      return;
    }
    drawerHandoff.current = false;
    sidebarSearch.dismiss();
    // Return focus to the menu button unless something else (a located message) already took it.
    if (!active || active === document.body || drawerPanel.current?.contains(active)) {
      const opener = drawerOpener.current;
      if (opener?.isConnected) opener.focus({ preventScroll: true });
      else (active as HTMLElement | null)?.blur?.();
    }
  }, [drawer, sidebarSearch, drawerHandoff]);

  function openPrompt() {
    window.clearTimeout(promptTimer.current);
    setFocused(false);
    setPrompt({ open: true, reveal: feedPromptReveal });
  }

  function closePrompt() {
    setPrompt((current) => current && { ...current, open: false });
    window.clearTimeout(promptTimer.current);
    // Closing takes about 540 ms; keep the editor drawn behind the page until it is covered.
    promptTimer.current = window.setTimeout(() => setPrompt((current) => current?.open ? current : undefined), 560);
  }
  useEffect(() => () => window.clearTimeout(promptTimer.current), []);

  function navigate(next: MobileTab) {
    sidebarSearch.dismiss();
    if (next !== "feed") setPrompt(undefined);
    if (next !== "library") { library.closePreview(false); library.closeSystemFiles(); }
    if (next !== "goals") goalView.setCompleted(false);
    setAppReturn(undefined);
    setChatReturn(undefined);
    setTab(next);
    setDrawer(false);
    setMore(false);
    setFocused(false);
  }

  function selectSlot(slot: TabSlot, fromDrawer = false) {
    const app = slotApp(slot);
    if (app) {
      if (fromDrawer) closeDrawerForChoice();
      selectSession(app);
      navigate("chat");
      return;
    }
    const next = slotTab(slot) ?? "chat";
    if (next === "chat") {
      if (fromDrawer && session && session.id !== mainChat?.id) closeDrawerForChoice();
      returnToMainChat();
    }
    navigate(next);
  }

  function openAppFrom(origin: MobileTab, id: string) {
    changePage("push", () => {
      navigate("chat");
      workspaceHandoff.appReturn = origin;
      setAppReturn(origin);
      openApp(id);
    });
    // The rebuilt workspace has read it by now; never let it reach a later, unrelated rebuild.
    window.setTimeout(() => { workspaceHandoff.appReturn = undefined; }, 0);
  }

  function leaveApp() {
    if (!backTo) return;
    changePage("pop", () => {
      workspaceHandoff.tab = backTo;
      if (backTo === "chat") returnToReading(chatReturn);
      if (backTo === "chat" && chatReturn && chatReturn !== mainChat?.id && sessions.some((item) => item.id === chatReturn)) selectSession(chatReturn);
      else returnToMainChat();
    });
    window.setTimeout(() => { workspaceHandoff.tab = undefined; }, 0);
  }

  /** An app card in the chat grows into the app's page. */
  function openAppCard(id: string, card?: HTMLElement) {
    const from = session?.kind === "app" ? undefined : session?.id;
    const open = () => {
      navigate("chat");
      if (from) {
        workspaceHandoff.appReturn = "chat";
        workspaceHandoff.chatReturn = from;
        setAppReturn("chat");
        setChatReturn(from);
      }
      openApp(id);
    };
    window.setTimeout(() => { workspaceHandoff.appReturn = undefined; workspaceHandoff.chatReturn = undefined; }, 1000);
    if (!sessions.some((item) => item.id === id)) open();
    else if (card && knownAppKind(id) !== "other") changePage("zoom", open, card);
    else changePage("push", open);
  }

  function restoreTab(page: BuiltInTab) {
    const target = tabLayout.slots.find((slot) => slotApp(slot) !== undefined);
    if (target) tabLayout.replace(target, `tab:${page}`);
    selectSlot(`tab:${page}`, true);
  }

  function begin(input: SessionCreation) {
    setDrawer(false);
    setMore(false);
    create(input);
  }

  function openSettings(name: SettingsTab, connector?: string) {
    setInitialConnector(typeof connector === "string" ? connector : undefined);
    setDrawer(false);
    setMore(false);
    // Over the assistant panel when it is open: closing the settings returns to it.
    setSettings(name);
  }
  const connectionFeedback = recovery.phase ? undefined
    : <ConnectionFeedback error={error} reconnect={reconnect} configure={() => openSettings("connection")} />;

  function useDraft(text: string, focus = false) {
    setDraftSeed({ text, focus });
    navigate("chat");
  }


  const shared = { session, conversation, modelOverride, models, identity, updateIdentity, selectModel };
  const hasTextModel = models.length > 0;
  const drawerVisible = drawer || archivedOpen;
  function openDrawer() {
    const active = document.activeElement;
    drawerOpener.current = active instanceof HTMLElement && active !== document.body ? active : null;
    setFocused(false);
    void refreshSessions();
    setDrawer(true);
  }

  /** Leaves the drawer for a choice made inside it. If that rebuilds the workspace, the new one closes it. */
  function closeDrawerForChoice() {
    // Read by the next workspace if the choice rebuilds it; otherwise cleared when this one closes.
    drawerHandoff.current = true;
    setDrawer(false);
  }

  useDrawerDrag(shell, {
    open: drawer,
    enabled: !archivedOpen && !profile && !settings && !shareNotice && !prompt && !(keyboard && !drawer),
    width: () => drawerPanel.current?.offsetWidth ?? 0,
    settle: (open) => {
      if (open && !drawer) openDrawer();
      else if (!open) setDrawer(false);
    },
    track: (offset, dragging = true) => {
      const root = shell.current;
      const side = drawerPanel.current;
      const surface = root?.querySelector<HTMLElement>("[data-mobile-surface]");
      const veil = root?.querySelector<HTMLElement>("[data-drawer-veil]");
      if (!root || !side || !surface) return;
      if (offset === undefined) {
        root.removeAttribute("data-drawer-dragging");
        root.removeAttribute("data-drawer-frozen");
        for (const element of [side, surface]) element.style.removeProperty("translate");
        side.style.removeProperty("visibility");
        veil?.style.removeProperty("opacity");
        return;
      }
      const width = side.offsetWidth || 1;
      root.toggleAttribute("data-drawer-dragging", dragging);
      root.toggleAttribute("data-drawer-frozen", !dragging);
      // Page and sidebar move together at the same speed.
      surface.style.translate = `${offset}px`;
      side.style.translate = `${offset - width}px`;
      side.style.visibility = "visible";
      if (veil) veil.style.opacity = `calc(var(--veil) * ${offset / width})`;
    },
  });
  return (
    <div ref={shell} data-testid="sprout-mobile-shell" data-drawer-open={drawer || undefined}
      style={{ "--page-header-inset": `${portraitMetrics.headerHeight + 12 + (portraitSize !== "hidden" && (showActivity || recovery.phase) ? 40 : 0)}px` } as import("react").CSSProperties}
      className="group/shell relative flex h-dvh min-h-0 w-full min-w-0 overflow-hidden overscroll-x-none bg-background font-sans text-foreground data-[drawer-dragging]:select-none">
      {/* Stays mounted so the sidebar slides in with the page; hidden and inert while closed. */}
      <MobileDrawer updateOffered={Boolean(serverUpdate)} panel={drawerPanel} open={drawer} title={identity.name} slots={tabLayout.slots} activeSlot={displayedApp && !appSlot ? undefined : activeSlot}
        selectSlot={(slot) => selectSlot(slot, true)} placeSlot={tabLayout.place} restoreTab={restoreTab}
        createApp={prefillMainChat && (() => { closeDrawerForChoice(); navigate("chat"); prefillMainChat(`帮我做一个${term.app}，用来`); })}
        sessions={sessions} sessionID={session?.id} sessionFeedback={!sessionsReady ? connectionFeedback : undefined}
        selectSession={(id) => { closeDrawerForChoice(); selectSession(id); navigate("chat"); }} create={begin} settings={() => openSettings("root")}
        management={management} search={sidebarSearch} close={() => { closeDrawerForChoice(); navigate("chat"); }}
        className={cn(drawerMotion, drawer ? "visible translate-x-0" : "invisible -translate-x-full",
          "group-data-[drawer-dragging]/shell:transition-none group-data-[drawer-frozen]/shell:transition-none")} />
      {prompt && tab === "feed" && <div className="absolute inset-0 bg-black">
        <FeedPromptPanel open={prompt.open} close={closePrompt} saved={() => setPromptRevision((value) => value + 1)}
          reveal={(reveal) => setPrompt((current) => current?.open && current.reveal !== reveal ? { ...current, reveal } : current)} />
      </div>}
      <div data-mobile-surface="" data-feed-prompt-open={prompt?.open || undefined}
        style={{ "--sprout-dock": showsTabs ? tabBarDock : "env(safe-area-inset-bottom)",
          translate: prompt?.open && tab === "feed" ? `0 calc(var(--top-inset) + ${prompt.reveal}px)` : undefined } as CSSProperties}
        inert={drawerVisible}
        className={cn("relative flex h-full w-full min-w-0 shrink-0 flex-col overflow-hidden bg-background", drawerMotion,
          "group-data-[drawer-dragging]/shell:transition-none group-data-[drawer-frozen]/shell:transition-none group-data-[drawer-dragging]/shell:rounded-s-[48px] group-data-[drawer-dragging]/shell:shadow-[-6px_0_30px_#00000022]",
          drawerVisible && "translate-x-[79%] rounded-s-[48px] shadow-[-6px_0_30px_#00000022]",
          prompt && tab === "feed" && "motion-safe:duration-[480ms] motion-safe:ease-[cubic-bezier(0.18,0.9,0.22,1)]",
          prompt?.open && tab === "feed" && "rounded-4xl")}>
        {/* The page fades toward the canvas as it is pushed aside. */}
        <div aria-hidden="true" data-drawer-veil=""
          className={cn("pointer-events-none absolute inset-0 z-40 bg-background [--veil:0.55] dark:[--veil:0.45] motion-safe:transition-opacity motion-safe:duration-280 motion-safe:ease-[cubic-bezier(0.25,1,0.5,1)] group-data-[drawer-dragging]/shell:transition-none group-data-[drawer-frozen]/shell:transition-none",
            drawerVisible ? "opacity-[var(--veil)]" : "opacity-0")} />
        {prompt && tab === "feed" && <button type="button" aria-label={`关闭${term.feed}版块说明`} tabIndex={prompt.open ? 0 : -1} onClick={closePrompt}
          className={cn("absolute inset-0 z-50 bg-black motion-safe:transition-opacity motion-safe:duration-[480ms]", prompt.open ? "opacity-50" : "pointer-events-none opacity-0")} />}
        {completedGoals && <header className="pointer-events-none absolute inset-x-0 top-0 z-20 bg-linear-to-b from-[#f8f8f8] to-transparent px-4 pt-[var(--top-inset)] dark:from-[#171717]">
          <Button type="button" variant="glass" size="icon" aria-label={`返回${term.goal}`} title={`返回${term.goal}`}
            className="pointer-events-auto size-11 rounded-full" onClick={() => changePage("pop", () => goalView.setCompleted(false))}>
            <ChevronLeft aria-hidden="true" />
          </Button>
        </header>}
        {!completedGoals && !displayedApp && <div className="contents" inert={tab === "library" && Boolean(library.preview || library.systemFiles)}><MobileHeader tab={tab} identity={identity} status={assistantStatus?.status} workKind={assistantStatus?.workKind} activity={showActivity ? <AssistantActivity snapshot={assistantStatus}
          messages={tab === "chat" ? conversation.messages : undefined} className="block max-w-full truncate text-center font-medium text-muted-foreground [&>button]:block [&>button]:truncate" /> : undefined}
          menu={openDrawer} profile={() => setProfile(lastProfileTab())} profileTrigger={profileTrigger}
          recovery={profile ? { ...recovery, phase: undefined } : recovery}
          showsCall={showsCall} voice={{ call: voice, allowed: canCall }} sideOptions={sideOptions}
          moreOpen={tab === "feed" ? Boolean(prompt?.open) : more} more={() => tab === "feed" ? openPrompt() : setMore((open) => !open)}
          goalOptions={tab === "goals" && !goalView.completed ? <GoalOptions view={goalView} className="pointer-events-auto size-11" /> : undefined} /></div>}
        {tab === "chat" && !displayedApp && voice.toast}
        {callSetup.view}
        <Popover.Root modal open={more && tab === "library" && !displayedApp} onOpenChange={setMore}>
          {/* The header's … button, which opens it. */}
          <Popover.Anchor className="pointer-events-none absolute end-5 top-[calc(var(--top-inset)+44px)] w-11" />
          <Popover.Portal>
            <Popover.Content align="end" sideOffset={6} aria-label={`${term.library}选项`} onCloseAutoFocus={(event) => event.preventDefault()}
              className={cn(pressMenuPanel, "flex w-48 max-w-[calc(100vw-40px)] flex-col gap-0.5")}>
              <ResourceLibraryOptions view={library} close={() => setMore(false)} />
            </Popover.Content>
          </Popover.Portal>
        </Popover.Root>
        {((connectionFeedback && (!sessionsReady || error)) || primaryFeedback) && tab === "chat" && !drawerVisible && !displayedApp && (
          <div className="absolute inset-x-4 top-[calc(var(--top-inset)+104px)] z-20 flex flex-col items-center gap-3">
            {(!sessionsReady || error) && connectionFeedback}
            {primaryFeedback}
          </div>
        )}
        <main className="flex min-h-0 min-w-0 flex-1 flex-col">
          <div className={tab === "chat" && !displayedApp ? "contents" : "hidden"}>
            <Chat mobile keyboard={keyboard} voiceCallActive={voice.open}
              headerInset={voiceHero ? `calc(${voiceHero}px - var(--top-inset) + 10px)` : undefined} session={session} conversation={conversation} canCompose={canCompose} recovery={recovery} modelOverride={modelOverride} hasTextModel={hasTextModel} onModelsUpdated={applyServiceModels} identity={identity}
              onGoalConversation={discussGoal && ((goal, intent) => { navigate("chat"); discussGoal(goal, intent); })}
              executeIdea={executeIdea} composerDrafts={composerDrafts} inventoryRevision={inventoryRevision}
              draftSeed={incomingDraft ?? draftSeed} onDraftSeedConsumed={() => { consumeDraft(); setDraftSeed(undefined); }}
              chatStart={chatStart} onChatStartConsumed={consumeChatStart}
              locateTarget={locateTarget} onLocateSettled={onLocateSettled}
              onFocusChange={setFocused} onStickersChange={setStickersOpen}
              startSideChat={startSideChat} sideChat={sideChat}
              onOpenApp={openAppCard}
              onOpenConnectorSettings={(id) => openSettings("connections", id)}
              onActivity={remember} onNotice={voice.notify} />
          </div>
          {displayedApp ? (
            <section aria-label={displayedApp.kind === "static" ? `静态${term.app}` : `动态${term.app}`} data-testid="sprout-mobile-dynamic-app"
              data-app-kind={displayedApp.kind} data-transition="app" style={appInsets}
              className="relative flex min-h-0 min-w-0 flex-1 flex-col">
              <MobileAppHeader key={displayedApp.id} sessionID={displayedApp.id} kind={displayedApp.kind}
                title={sessions.find((item) => item.id === displayedApp.id)?.title ?? ""} avatar={identity.avatar} status={assistantStatus?.status} workKind={assistantStatus?.workKind}
                openDrawer={openDrawer}
                back={backTo && { label: backTo === "library" ? `返回${term.library}` : backTo === "chat" ? "返回聊天" : "返回", action: leaveApp }} />
              <AppTabBar value={showsTabs}>
                <AppStage key={displayedApp.id} appID={displayedApp.id}>{displayedApp.content}</AppStage>
              </AppTabBar>
              {/*
                R5-UI-11: a right swipe from the left edge only opens the sidebar; it never leaves the app. The app
                page is a frame that would swallow the touch, so a transparent strip keeps the edge for the drawer
                gesture (24 px, the drawer's own edge). Taps and vertical drags on it do nothing; the app below keeps
                its scroll and controls, and closing the sidebar returns to the same app and state.
              */}
              {!drawer && <div aria-hidden="true" data-testid="app-drawer-edge" className="absolute inset-y-0 start-0 z-20 w-6 touch-pan-y" />}
            </section>
          ) : tab === "chat" ? null : tab === "library" ? (
            <div className="relative min-h-0 flex-1 overflow-hidden">
              <div inert={Boolean(library.preview || library.systemFiles)} className={cn("absolute inset-0 overflow-y-auto overscroll-y-contain px-4 pb-[calc(16px+var(--sprout-dock))]", contentInset)} data-testid="library-scroll">
                <ResourceLibrary sessionID={session?.id} view={library} apps={{
                  list: sessions,
                  open: (id) => openAppFrom("library", id),
                  openChat: (id) => { navigate("chat"); openAppChat(id); },
                }} />
              </div>
              {library.preview && <FileDetail key={library.previewKey} item={library.preview} pin={library.previewPin} close={library.closePreview} />}
              {library.systemFiles && <SystemFiles close={library.closeSystemFiles} />}
            </div>
          ) : (
            <MobilePage tab={tab} mainChat={mainChat} sessionID={session?.id} inventoryRevision={inventoryRevision}
              modelOverride={modelOverride} hasTextModel={hasTextModel} contentInset={contentInset} goalView={goalView}
              canStart={!recovery.phase && sessionsReady && Boolean(mainChat) && hasTextModel} startGoal={(category, text) => { navigate("chat"); startGoal(category, text); }}
              startIdea={(text) => { navigate("chat"); startIdea(text); }}
              executeIdea={async (...args) => { await executeIdea(...args); navigate("chat"); }} discussGoal={discussGoal && ((goal, intent) => { navigate("chat"); discussGoal(goal, intent); })}
              discussPost={(post) => { navigate("chat"); discussPost(post); }}
              editPrompt={openPrompt} feedTools={feedTools} promptRevision={promptRevision} />
          )}
        </main>
        {showsTabs && <MobileTabs slots={corner ? cornerSlots(tabLayout.slots) : tabLayout.slots}
          assistant={corner ? { avatar: identity.avatar, name: identity.name, status: assistantStatus?.status, workKind: assistantStatus?.workKind,
            calling: voice.open, trigger: profileTrigger, open: () => setProfile(lastProfileTab()) } : undefined}
          active={activeSlot ?? "tab:chat"} select={(slot) => selectSlot(slot)}
          appTitle={(id) => sessions.find((item) => item.id === id)?.title || term.app} />}
      </div>
      {drawer && <button type="button" aria-label="关闭侧边栏" data-testid="sprout-mobile-drawer-scrim" onClick={() => setDrawer(false)} className="absolute inset-y-0 end-0 z-30 w-[21%] rounded-s-[48px] bg-black/[0.015] group-data-[drawer-dragging]/shell:pointer-events-none" />}
      {profile && <MobileProfile {...shared} updateOffered={Boolean(serverUpdate)} recovery={recovery} assistantStatus={assistantStatus} start={profile} trigger={profileTrigger} close={() => setProfile(undefined)} share={() => { setProfile(undefined); setShareNotice(true); }} openSettings={openSettings}
        editName={() => { setProfile(undefined); useDraft(assistantRenamePrompt, true); }}
        editAvatar={() => { setProfile(undefined); useDraft(assistantAvatarPrompt, true); }}
        openChat={(id) => {
          if (!openChat(id)) return false;
          setProfile(undefined);
          navigate("chat");
          return true;
        }}
        editTask={(task) => {
          if (!editScheduledTask(task)) return false;
          setProfile(undefined);
          navigate("chat");
          return true;
        }} />}
      {settings && <SettingsScreen {...shared} conversationConnected={conversation.connected} applyServiceModels={applyServiceModels}
        initial={settings} initialConnector={initialConnector} close={() => setSettings(undefined)} openArchived={() => {
        setSettings(undefined);
        setProfile(undefined);
        setArchivedOpen(true);
      }} />}
      {archivedOpen && archive(() => {
        setArchivedOpen(false);
        setSettings("traffic");
      })}
      {shareNotice && <AlertCard title="分享" message="此实例尚未启用会话分享。" close={() => setShareNotice(false)} />}
    </div>
  );
}

// About 280 ms with no bounce, most of the distance in the first 100 ms (UI reference: sidebar open/close).
const drawerMotion = "motion-safe:transition-[translate,visibility] motion-safe:duration-280 motion-safe:ease-[cubic-bezier(0.25,1,0.5,1)]";

/**
 * iOS AppScreen: the app runs under its top bar and down to the screen's edge. The bar's bottom edge and the room
 * for the tab bar (or the home indicator without one) are handed to the page as `--sprout-app-top` and
 * `--sprout-app-bottom`.
 */
const appInsets = {
  "--sprout-app-top": "calc(var(--top-inset) + 44px)",
  "--sprout-app-bottom": "var(--sprout-dock)",
} as CSSProperties;

/**
 * The top bar shared by dynamic and static apps on phones (R5-UI-11, iOS AppScreen), floating over the page:
 * sidebar (or back), the assistant's portrait and the app menu as a bottom sheet (iOS `AppActionSheet`):
 * 重命名, 下载 for static pages, 移入资源 or 移到侧栏, 删除.
 */
function MobileAppHeader({ sessionID, kind, title, avatar, status, workKind, openDrawer, back }: {
  sessionID: string; kind: "static" | "dynamic"; title: string; avatar: Identity["avatar"]; status?: AssistantStatus["status"]; workKind?: string;
  openDrawer: () => void;
  /** Set when the app was opened from another page, which then shows a back arrow instead of the sidebar. */
  back?: { label: string; action: () => void };
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const libraryOnly = useLibraryOnlyApps().has(sessionID);
  const run = useAppActions();
  const actions = appActions(kind, libraryOnly).map((action): SheetAction => ({
    id: action, title: appActionTitle[action], icon: <Glyph name={appActionGlyph[action]} size={22} />,
    destructive: action === "delete", run: () => run(action, { id: sessionID, title }),
  }));
  const showsAvatar = usePortraitPlacement() === "top";
  const control = "pointer-events-auto size-11 rounded-full bg-card/60 p-0";
  return <>
    <header data-testid="sprout-mobile-dynamic-header" data-transition="app-header" className="pointer-events-none absolute inset-x-0 top-0 z-20 grid grid-cols-[44px_minmax(0,1fr)_44px] items-center gap-2 px-5 pt-[var(--top-inset)]">
      {back ? <Button type="button" aria-label={back.label} title={back.label} variant="glass" className={control} onClick={back.action}>
        <ChevronLeft aria-hidden="true" className="size-[22px]!" strokeWidth={1.8} />
      </Button> : <Button type="button" aria-label="打开侧边栏" variant="glass" className={control} onClick={() => { tapHaptic(); openDrawer(); }}>
        <Glyph name="menu" size={26} />
      </Button>}
      <span aria-hidden="true" data-testid="sprout-mobile-dynamic-avatar" className="block size-11 justify-self-center overflow-hidden rounded-full">
        {showsAvatar && <AvatarPortrait avatar={avatar} status={status} workKind={workKind} className="size-full" />}
      </span>
      <Button type="button" aria-label={`${term.app}操作`} aria-haspopup="dialog" aria-expanded={menuOpen} variant="glass" className={control}
        onPointerDown={tapHaptic} onClick={() => setMenuOpen(true)}>
        <Glyph name="more" size={26} />
      </Button>
    </header>
    <AppActionSheet open={menuOpen} onOpenChange={setMenuOpen} title={`${term.app}操作`} actions={actions} />
  </>;
}


/**
 * iOS leaves the page at its full height behind the keyboard and pushes it up instead, header first. While the keyboard
 * is out, the shell is therefore laid over the part that can still be seen.
 */
function useMobileKeyboard(shell: { current: HTMLDivElement | null }, focused: boolean) {
  const [occluded, setOccluded] = useState(false);
  const closedHeight = useRef(0);
  const focusedNow = useRef(false);
  const keyboardWasVisible = useRef(false);
  const measure = useRef<() => void>(() => {});

  useLayoutEffect(() => {
    const element = shell.current;
    const viewport = window.visualViewport;
    if (!element || !viewport) return;
    let width = viewport.width;
    let recoveryTimer: number | undefined;

    function place(element: HTMLDivElement) {
      if (!viewport || !keyboardWasVisible.current) {
        if (element.style.height) window.scrollTo(0, 0);
        element.style.removeProperty("top");
        element.style.removeProperty("height");
        element.style.removeProperty("--sprout-keyboard-gap");
        element.style.removeProperty("--sprout-keyboard-height");
        return;
      }
      element.style.top = `${Math.max(0, viewport.pageTop)}px`;
      element.style.height = `${viewport.height}px`;
      // The keyboard covers the home indicator, so the composer needs no room for it.
      element.style.setProperty("--sprout-keyboard-gap", "8px");
      element.style.setProperty("--sprout-keyboard-height", `${Math.max(0, closedHeight.current - viewport.height)}px`);
    }

    function fit() {
      if (!viewport || !element || viewport.scale !== 1) return;
      window.clearTimeout(recoveryTimer);
      const height = viewport.height;
      if (Math.abs(viewport.width - width) > 24) {
        width = viewport.width;
        closedHeight.current = height;
        keyboardWasVisible.current = false;
      }
      if (!closedHeight.current) closedHeight.current = height;
      if (focusedNow.current && closedHeight.current - height > 48) keyboardWasVisible.current = true;
      if (!focusedNow.current && closedHeight.current - height <= 6) keyboardWasVisible.current = false;
      if (!focusedNow.current && !keyboardWasVisible.current) closedHeight.current = height;
      place(element);
      setOccluded(keyboardWasVisible.current);

      // Some address bars change height while the keyboard closes. Keep the
      // navigation out of the keyboard transition, then accept the settled viewport.
      if (!focusedNow.current && keyboardWasVisible.current && closedHeight.current - height < 96) {
        recoveryTimer = window.setTimeout(() => {
          if (!focusedNow.current) {
            closedHeight.current = viewport.height;
            keyboardWasVisible.current = false;
            place(element);
            setOccluded(false);
          }
        }, 300);
      }
    }

    measure.current = fit;
    fit();
    viewport.addEventListener("resize", fit);
    viewport.addEventListener("scroll", fit);
    window.addEventListener("resize", fit);
    return () => {
      window.clearTimeout(recoveryTimer);
      viewport.removeEventListener("resize", fit);
      viewport.removeEventListener("scroll", fit);
      window.removeEventListener("resize", fit);
      for (const name of ["top", "height", "--sprout-keyboard-gap", "--sprout-keyboard-height"]) element.style.removeProperty(name);
    };
  }, [shell]);

  useLayoutEffect(() => {
    focusedNow.current = focused;
    measure.current();
  }, [focused]);

  return focused || occluded;
}

function MobilePage({ tab, mainChat, sessionID, inventoryRevision, modelOverride, hasTextModel, startGoal, startIdea, executeIdea, canStart, discussPost, discussGoal, contentInset, goalView, editPrompt, feedTools, promptRevision }: {
  editPrompt: () => void;
  feedTools: React.MutableRefObject<FeedTools>;
  promptRevision: number;
  tab: Exclude<MobileTab, "chat" | "library">;
  mainChat?: Session;
  sessionID?: string;
  inventoryRevision: number;
  modelOverride?: string;
  hasTextModel: boolean;
  startGoal: (category: GoalCategory, text: string) => void;
  startIdea: (text: string) => void;
  executeIdea: (id: string, selection: IdeaSelection, requestID: string) => Promise<void>;
  canStart: boolean;
  discussPost: (post: FeedPost) => void;
  discussGoal?: (goal: OwnedGoal, intent?: GoalIntent) => void;
  contentInset: string;
  goalView: GoalView;
}) {
  return (
    <div className={cn("min-h-0 flex-1 overflow-y-auto overscroll-y-contain pb-[calc(16px+var(--sprout-dock))]", contentInset)}>
      {/* iOS SectionScroll: 25-point bold titles, 16-point gutters, content capped at 660 points. */}
      <div className="mx-auto w-full max-w-[692px] px-4">
        {tab === "feed" ? <>
          <h1 className="mb-[13px] text-3xl leading-[30px] font-bold">{term.feed}</h1>
          <Suspense fallback={<FeedSkeleton />}><Feed modelOverride={modelOverride} hasTextModel={hasTextModel} sessionID={mainChat?.id} discuss={discussPost}
            editPrompt={editPrompt} tools={feedTools} promptRevision={promptRevision} /></Suspense>
        </> : tab === "goals" ? (
          <Goals sessionID={sessionID} creationSessionID={mainChat?.id}
            inventoryRevision={inventoryRevision} startGoal={startGoal} canStart={canStart}
            discussGoal={discussGoal} view={goalView} />
        ) : (
          <Suspense fallback={<IdeasSkeleton />}><Ideas canStart={canStart} start={startIdea} execute={executeIdea} /></Suspense>
        )}
      </div>
    </div>
  );
}
