import { ChevronLeft } from "@/components/ui/icons";
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { listenForNotificationClicks, resolveNotification } from "@/features/notifications/web-push";
import { APIError, api, isConnectionFailure, newRequestID } from "@/client/api";
import type { FeedPost, GoalCategory, GoalIntent, IdeaSelection, MessageSearchHit, OwnedGoal, Session, SessionCreation, Task } from "@/client/api";
import { errorMessage } from "@/client/format";
import { hasMultiplexedStreams, notifySharedChange } from "@/client/live-transport";
import { AlertCard } from "@/components/ui/alert-card";
import { Button } from "@/components/ui/button";
import { glassPress, glassSurface } from "@/components/ui/glass";
import type { ChatStart } from "@/features/chat/chat";
import type { CachedChatDraft, ChatDraftSeed } from "@/features/chat/submission";
import { useConversation } from "@/features/chat/use-conversation";
import { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { useUserTimeZoneSync } from "@/features/settings/user-time-zone";
import { useAssistantResetWatch } from "@/features/settings/assistant-reset";
import type { TimeZoneClient } from "@/features/settings/user-time-zone";
import { Goals } from "@/features/goals/goals";
import { GoalOptions, useGoalView } from "@/features/goals/goal-options";
import { Library } from "@/features/library/library";
import type { LibrarySection } from "@/features/library/library";
import { ImageImport } from "@/features/library/image-import";
import { ChatVideoImport } from "@/features/library/video-import";
import { MobileWorkspace } from "@/features/mobile/workspace";
import type { SettingsTab } from "@/features/settings/settings";
import { SettingsScreen } from "@/features/settings/settings-screen";
import { AvatarStage, AvatarStageProvider, useAvatarStageActive } from "@/features/identity/avatar-host";
import { AssistantLook, AvatarPortrait } from "@/features/identity/portrait";
import { phoneQuery } from "@/lib/phone";
import { openIssues } from "@/lib/repository";
import { cn } from "@/lib/utils";
import { useIdentity } from "@/features/identity/use-identity";
import { useAssistantStatus } from "@/features/identity/use-assistant-status";
import { useGoalMilestones } from "@/features/identity/avatar-milestone";
import { ArchivedChatPanel, ArchivedSideChats, SideChatActionDialog, SideChatMenu } from "@/features/sessions/lifecycle";
import { AppAccent } from "@/features/apps/app-accent";
import { useChatAccent } from "@/features/identity/bubble-colors";
import { useSkinSync } from "@/features/identity/skins";
import { usePortraitPlacement } from "@/lib/browser-theme";
import { term, useSkinTheme } from "@/lib/skin-theme";
import { AssistantDetailsButton, HeaderControls } from "@/components/ui/header-controls";
import { AppActionsProvider } from "@/features/apps/app-actions";
import { useHeaderVoiceCall, VoiceCallControl } from "@/features/voice/call-chrome";
import { IncomingCallCard, useIncomingCall } from "@/features/voice/incoming-call";
import type { AnsweredCall } from "@/features/voice/incoming-call";
import type { SideChatAction, SideChatManagement } from "@/features/sessions/lifecycle";
import { AppPending } from "@/features/apps/app-frame-shell";
import { knownAppKind } from "@/features/apps/app-menu";
import { ChatDrawer, ChatsButton, DesktopNameplate, Rail } from "./chrome";
import type { DesktopPage as Page, Panel } from "./chrome";
import { CreateSessionDialog } from "./create-session-dialog";
import { DesktopPage } from "./desktop-page";
import { ShortcutsDialog, useDesktopShortcuts } from "./desktop-shortcuts";
import { markdownReady } from "@/features/chat/message-markdown";
import { picturesSettled } from "@/components/ui/kept-picture";
import { dismissLaunch } from "./launch";
import { announceReady, nativeSurface, useDragRegions, useNativeCommands } from "@/lib/native-shell";
import type { NativeCommand } from "@/lib/native-shell";
import { readPreference, savePreference } from "./preference";
import { QuickChatSurface } from "./quick-chat";
import { SearchPalette } from "./search-palette";
import { AppPage } from "./app-page";
import { useSearchHits } from "./use-search-hits";
import { useSessionInventory } from "./use-session-inventory";
import type { SessionInventory } from "./use-session-inventory";
import { useAppView } from "./use-app-view";
import { useViewport } from "./use-viewport";
import { UtilityDialog } from "./utility-dialog";
import type { Utility } from "./utility-dialog";
import { Workspace } from "./workspace";
import { ConnectionFeedback, ConnectionLabel, Failure, Loading } from "@/components/ui/feedback";
import { FeedSkeleton, IdeasSkeleton } from "@/components/ui/skeleton";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import type { FeedTools } from "@/features/feed/feed";
import { HTTPSHelp } from "@/features/voice/https-help";
import { useCallSetup } from "@/features/onboarding/call-setup";

/** The user's time zone on the service (docs/tech/api/http-sse.md). */
const timeZoneClient: TimeZoneClient = {
  read: (signal) => api.userTimeZone(signal),
  write: (timeZone, revision, signal) => api.changeUserTimeZone(timeZone, revision, signal),
  classify: (error) => error instanceof APIError && error.status === 409 ? { kind: "conflict" }
    : isConnectionFailure(error) ? { kind: "transport" } : { kind: "other" },
};

type PendingSessionCreation = { input: SessionCreation; workspaceKey: number };
const modelKey = "sprout.model.v1";
// Desktop design breakpoints: below 768 the phone layout, 768–979 the rail only, 980 and up the secondary columns.
const desktopQuery = "(min-width: 980px)";
const drawerPinKey = "sprout.desktop.drawerPinned.v1";
const Ideas = lazy(() => import("@/features/ideas/ideas").then(({ Ideas }) => ({ default: Ideas })));
const Feed = lazy(() => import("@/features/feed/feed").then(({ Feed }) => ({ default: Feed })));
const loadPublishedApp = () => import("@/features/apps/published-app");
const loadDynamicApp = () => import("@/features/apps/dynamic-app");
const PublishedApp = lazy(() => loadPublishedApp().then(({ PublishedApp }) => ({ default: PublishedApp })));
const DynamicApp = lazy(() => loadDynamicApp().then(({ DynamicApp }) => ({ default: DynamicApp })));

export function App() {
  useSkinTheme(); // A skin can rename the parts of the app, so all of it draws again when the skin changes.
  // Desktop pages beside the rail. 动态、灵感、目标 are pages on the desktop, not dialogs.
  const [page, setPage] = useState<Page>("chat");
  const [split, setSplit] = useState(false);
  const splitOpen = useRef(false);
  splitOpen.current = split;
  const leavePage = (target: Page) => setPage((current) => current === target && !splitOpen.current ? "chat" : current);
  const setGoalsOpen = (open: boolean) => open ? setPage("goals") : leavePage("goals");
  const setIdeasOpen = (open: boolean) => open ? setPage("ideas") : leavePage("ideas");
  const setFeedOpen = (open: boolean) => open ? setPage("feed") : leavePage("feed");
  const goalView = useGoalView();
  const [palette, setPalette] = useState(false);
  const feedTools = useRef<FeedTools>({});
  const attachPicker = useRef<HTMLInputElement>(null);
  const [desktopAttach, setDesktopAttach] = useState<{ file: File; video: boolean; key: number }>();
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const [drawerPinned, setDrawerPinned] = useState(() => readPreference(drawerPinKey) === "1");
  const [drawerSearch, setDrawerSearch] = useState(0);
  const [incomingDraft, setIncomingDraft] = useState<ChatDraftSeed>();
  const composerDrafts = useRef(new Map<string, CachedChatDraft>());
  const [chatStart, setChatStart] = useState<ChatStart>();
  const [sideAction, setSideAction] = useState<{ session: Session; action: SideChatAction }>();
  const newlyAcceptedSession = useRef<string>(undefined);
  const recoveryAttempt = useRef<(signal: AbortSignal) => Promise<void>>(undefined);
  const recovery = useConnectionRecovery(recoveryAttempt);
  const { reportFailure, isPaused } = recovery;
  const paused = Boolean(recovery.phase);
  const inventory = useSessionInventory(recovery);
  const { sessions, setSessions, selected, workspaceKey, sessionsReady, sideChatDraft, setSelection, primary, sessionsError, setSessionsError,
    models, modelsError, voiceAvailable, inventoryRevision, readSessions, refreshSessions, readWorkspace, applyServiceModels, reconnect } = inventory;
  const [preferredModel, setPreferredModel] = useState(() => readPreference(modelKey));
  const modelOverride = models.includes(preferredModel) ? preferredModel : undefined;
  const hasTextModel = models.length > 0;
  const pinMovePending = useRef(false);
  const [panel, setPanel] = useState<Panel>("activity");
  const [panelOverride, setPanelOverride] = useState<boolean>();
  const [chats, setChats] = useState(false);
  const [utility, setUtility] = useState<Utility | null>(null);
  const [quickNotice, setQuickNotice] = useState("");
  useEffect(() => {
    if (!quickNotice) return;
    const timer = window.setTimeout(() => setQuickNotice(""), 4000);
    return () => window.clearTimeout(timer);
  }, [quickNotice]);
  const [dictationNotice, setDictationNotice] = useState("");
  const [library, setLibrary] = useState<{ section: LibrarySection; search: boolean } | null>(null);
  const [settings, setSettings] = useState<SettingsTab>();
  const [initialConnector, setInitialConnector] = useState<string>();
  const settingsTrigger = useRef<HTMLElement | null>(null);
  const [creation, setCreation] = useState<PendingSessionCreation>();
  const visibleCreation = creation?.workspaceKey === workspaceKey ? creation : undefined;
  const activeCreation = useRef<PendingSessionCreation>(undefined);
  const launchError = sessionsError || modelsError;
  const desktop = useViewport(desktopQuery);
  const mobile = useViewport(phoneQuery);
  const { identity, update } = useIdentity(paused);
  useSkinSync(paused);
  const chatAccent = useChatAccent(identity.avatar);
  const placement = usePortraitPlacement();
  useGoalMilestones(paused);
  // Desktop: the assistant panel starts closed and opens from the avatar or ⌘.
  const panelOpen = panelOverride ?? false;

  useLayoutEffect(() => {
    activeCreation.current = visibleCreation;
    return () => { activeCreation.current = undefined; };
  }, [visibleCreation]);

  const selectedSession = sessions.find((item) => item.id === selected);
  const current = sideChatDraft ? undefined : selectedSession;
  const mainChat = sessions.find((item) => item.id === primary.id);
  const canDiscussGoal = Boolean(mainChat);
  const canUseCurrent = Boolean(current && (current.id === mainChat?.id || current.kind === "side_chat" || current.kind === "app"));
  const showsCall = canUseCurrent && Boolean(current && !current.archived && current.kind !== "app");
  const canCall = !paused && showsCall;
  const canStart = !paused && sessionsReady && Boolean(mainChat) && hasTextModel;
  // Desktop: the call lives in the chat header, as the phone's (iOS voice mode); another chat ends it.
  const [answeredCall, setAnsweredCall] = useState<AnsweredCall>();
  const [outgoingCall, setOutgoingCall] = useState<string>();
  const callJoined = () => { setAnsweredCall(undefined); setOutgoingCall(undefined); };
  const callSetup = useCallSetup(applyServiceModels);
  const voice = useHeaderVoiceCall(!mobile && showsCall && current && !current.archived ? current.id : undefined,
    { available: voiceAvailable, prepare: callSetup.prepare, answered: answeredCall, outgoing: mobile ? undefined : outgoingCall, allowed: canCall, joined: callJoined });
  // The Mac's quick chat has no call; its main window rings.
  const incoming = useIncomingCall(voiceAvailable && sessionsReady && nativeSurface !== "quick");
  const incomingCard = incoming.call && <IncomingCallCard call={incoming.call} name={identity.name || "Sprout"}
    avatar={<AvatarPortrait avatar={identity.avatar} className="size-full" />} decline={incoming.decline}
    accept={() => {
      const call = incoming.accept();
      if (!call) return;
      if (!openSourceChat(call.sessionId)) { void api.declineIncomingCall(call.id).catch(() => undefined); return; }
      if (!mobile) showChatPage();
      setAnsweredCall(call);
    }} />;
  const [callHeroUp, setCallHeroUp] = useState(false);
  const endCall = useRef(() => {});
  endCall.current = () => { if (voice.open || voice.inCall) voice.end(); };
  useEffect(() => {
    const onNative = (event: Event) => {
      const detail = (event as CustomEvent<{ type?: string }>).detail;
      if (detail?.type === "service.change") endCall.current();
    };
    window.addEventListener("sprout-native", onNative);
    return () => window.removeEventListener("sprout-native", onNative);
  }, []);
  const takeAcceptedSession = useCallback((id: string) => {
    if (newlyAcceptedSession.current !== id) return false;
    newlyAcceptedSession.current = undefined;
    return true;
  }, []);
  const conversation = useConversation(current?.id, { paused, isPaused, reportFailure, takeAcceptedSession });
  const { restore } = conversation;
  const mobileDrawerHandoff = useRef(false);
  // The desktop opens an app over the page in view and leaves the selected chat alone; on phones it is the selected session.
  const [openedApp, setOpenedApp] = useState("");
  const desktopApp = mobile ? undefined : sessions.find((item) => item.id === openedApp && item.kind === "app");
  const { appView, setAppView, closedAppView, setClosedAppView, appOpening, setAppOpening, cancelAppOpening, beginAppOpening, readApp,
    closeAppView, isReading, finishAppOpening } = useAppView({ app: mobile ? current : desktopApp, selected: mobile ? selected : openedApp, workspaceKey });
  const { messageSearch, locateTarget, setLocateTarget, consumeLocateTarget, searchOpening, searchNotice, cancelSearchOpen, openSearchHit } = useSearchHits({
    conversation, selection: { currentID: current?.id, sideChatDraft, sessions }, remember, selectSession, cancelAppOpening, closeAppView,
    showChat: () => { if (!splitOpen.current) showChatPage(); } });
  useLayoutEffect(() => {
    recoveryAttempt.current = async (signal) => {
      await readWorkspace(signal);
      await restore(signal);
    };
  }, [readWorkspace, restore]);
  const assistantStatus = useAssistantStatus(current?.id, paused);
  const assistantLook = useMemo(() => ({ avatar: identity.avatar, status: assistantStatus }), [identity.avatar, assistantStatus]);
  useUserTimeZoneSync(timeZoneClient, !paused && sessionsReady);
  useAssistantResetWatch(!paused && sessionsReady);
  const consumeChatStart = useCallback((id: string) => {
    setChatStart((pending) => pending?.id === id ? undefined : pending);
  }, []);

  /** Closes the desktop's open app; the page under it is as it was. */
  function leaveApp() {
    if (!openedApp) return;
    cancelAppOpening();
    closeAppView(openedApp);
    setOpenedApp("");
  }

  function openApp(id: string) {
    if (mobile) { selectSession(id); return; }
    cancelSearchOpen();
    if (id === openedApp) return;
    setChats(false);
    setAppView(undefined);
    setClosedAppView(undefined);
    setOpenedApp(id);
  }

  /** From a list: an app opens its page, everything else its messages. */
  function openSession(id: string) {
    if (sessions.some((item) => item.id === id && item.kind === "app")) openApp(id);
    else selectSession(id);
  }

  /** The conversation kept with an app. */
  function openAppChat(id: string) {
    selectSession(id);
    if (mobile) closeAppView(id);
    else showChatPage();
  }

  /** Where an approval seen in the panel is answered; false when that chat is not in the lists. */
  function openSourceChat(id: string): boolean {
    const source = sessions.find((item) => item.id === id && !item.archived);
    if (!source) return false;
    if (source.kind === "app") openAppChat(id);
    else selectSession(id);
    return true;
  }

  /** The desktop's chat page, without the page or the app that covered it. */
  function showChatPage() {
    leaveApp();
    setLibrary(null);
    setPage("chat");
  }

  function selectSession(id: string, keepComposer = false) {
    cancelSearchOpen();
    if (id !== selected || sideChatDraft) activeCreation.current = undefined;
    const sameApp = current?.id === id && current.kind === "app";
    const loadingSameApp = sameApp && isReading(id);
    if (mobile && !loadingSameApp) cancelAppOpening();
    setChatStart(undefined);
    setIncomingDraft(undefined);
    setLocateTarget(undefined);
    if (mobile) {
      setClosedAppView(undefined);
      if (appView?.id !== id) setAppView(undefined);
    }
    const explicit = Boolean(id && id !== mainChat?.id);
    setSelection((previous) => id === previous.id && !previous.sideChatDraft && explicit === previous.explicit
      ? previous : { ...previous, id, explicit, sideChatDraft: undefined, key: previous.key + (keepComposer ? 0 : 1) });
    setChats(false);
    // Beside the side-by-side chat the page stays in view.
    if (!splitOpen.current) showChatPage();
    if (!desktop) setPanelOverride(false);
    if (mobile && sameApp && closedAppView !== id && appView?.id !== id && !loadingSameApp) void readApp(id);
  }

  // A clicked Web notification (设置 → 通知) opens its message, or 动态 for a feed update.
  const openNotification = useRef<(notificationID: string) => Promise<void>>(undefined);
  openNotification.current = async (notificationID) => {
    const target = await resolveNotification(notificationID);
    if (!target) return;
    if (target.kind === "feed") openPage("feed");
    else if (!target.messageId) selectSession(target.sessionId);
    else await openSearchHit({ sessionId: target.sessionId, messageId: target.messageId } as MessageSearchHit, () => undefined);
  };
  useEffect(() => listenForNotificationClicks((notificationID) => void openNotification.current?.(notificationID)), []);

  const sidebarSearch = {
    search: messageSearch, opening: searchOpening, notice: searchNotice,
    open: (hit: MessageSearchHit, close: () => void) => void openSearchHit(hit, close),
    dismiss: cancelSearchOpen,
  };

  function discussPost(post: FeedPost) {
    if (!mainChat) return;
    selectSession(mainChat.id);
    setFeedOpen(false);
    setIncomingDraft({ text: "", focus: true, feedPost: {
      kind: "feed_post", id: post.id, title: post.title, iconName: post.icon, summary: post.body.trim().replace(/\s+/gu, " ").slice(0, 360),
    } });
  }

  function discussGoal(goal: OwnedGoal, intent?: GoalIntent) {
    if (!mainChat) return;
    if (intent && goal.parentGoalId) return;
    const title = goal.title?.trim() || goal.body.trim();
    selectSession(mainChat.id);
    setGoalsOpen(false);
    setIncomingDraft({
      text: intent === "add_subgoal" ? `我想添加一个关于以下内容的子${term.goal}：` : "",
      goalReference: { sessionId: goal.sessionId, goalId: goal.id, targetSessionId: mainChat.id, title, summary: goal.summary, intent },
    });
  }

  function editScheduledTask(task: Task): boolean {
    const source = sessions.find((session) => session.id === task.sessionId && !session.archived);
    if (!source || isPaused() || !(source.id === mainChat?.id || source.kind === "side_chat" || source.kind === "app")) return false;
    if (source.id !== current?.id) selectSession(source.id);
    else if (!splitOpen.current) showChatPage();
    if (mobile && source.kind === "app") closeAppView(source.id);
    setIncomingDraft({ text: `修改定时任务「${task.title}」：`, focus: true, targetSessionID: source.id });
    return true;
  }

  async function openReferencedApp(id: string) {
    if (sessions.some((item) => item.id === id && item.kind === "app")) {
      openApp(id);
      return;
    }
    const controller = beginAppOpening(id, "inventory");
    if (!controller) return;
    try {
      const list = await api.sessions(controller.signal);
      if (controller.signal.aborted) return;
      const app = list.find((item) => item.id === id && item.kind === "app");
      if (!app) {
        setAppOpening({ id, stage: "inventory", error: `这个${term.app}已不可用。` });
        return;
      }
      remember(app, false);
      openApp(id);
    } catch {
      if (!controller.signal.aborted) setAppOpening({ id, stage: "inventory", error: `暂时无法读取${term.app}列表，请重试。` });
    } finally {
      finishAppOpening(controller);
    }
  }

  function returnToMainChat() {
    selectSession(mainChat?.id ?? "");
  }

  /** Opens the main chat with a focused draft, e.g. 创建应用 from the sidebar (like iOS). */
  function prefillMainChat(text: string) {
    if (!mainChat || paused) return;
    selectSession(mainChat.id);
    setIncomingDraft({ text, focus: true, targetSessionID: mainChat.id });
  }

  /** The assistant takes over a setting from here: the main chat with the request ready to send. */
  function askInMainChat(text: string) {
    prefillMainChat(text);
    if (!mobile) showChatPage();
  }

  async function startSideChat(input: { id: string; text: string; model?: string; attachments?: string[]; stickerId?: string }) {
    if (!sideChatDraft) throw new Error("这条旁聊草稿已关闭。");
    return api.firstSideMessage(sideChatDraft, { requestId: input.id, text: input.text, model: input.model, attachments: input.attachments, stickerId: input.stickerId });
  }

  const management: SideChatManagement = {
    action: (session, action) => setSideAction({ session, action }),
    pinMoves: (session) => {
      const pinned = sessions.filter((item) => item.kind === "side_chat" && item.pinned && !item.archived);
      const index = pinned.findIndex((item) => item.id === session.id);
      if (index < 0) return {};
      const before = pinned[index - 1];
      const after = pinned[index + 1];
      return {
        up: before ? () => void movePinnedSideChat(session.id, { beforeChatId: before.id }) : undefined,
        down: after ? () => void movePinnedSideChat(session.id, { afterChatId: after.id }) : undefined,
      };
    },
  };

  async function movePinnedSideChat(id: string, position: { beforeChatId: string } | { afterChatId: string }) {
    if (pinMovePending.current || isPaused()) return;
    pinMovePending.current = true;
    try {
      await api.movePinnedSideChat(id, position);
      inventory.reload();
    } catch (failure) {
      setSessionsError(errorMessage(failure));
    } finally {
      pinMovePending.current = false;
    }
  }

  function updateSessionLifecycle(id: string, next?: Session) {
    if (!next || next.archived) {
      setSessions((items) => items.filter((item) => item.id !== id));
      if (selected === id) returnToMainChat();
    } else {
      setSessions((items) => items.some((item) => item.id === id)
        ? items.map((item) => item.id === id ? next : item) : [next, ...items]);
    }
    inventory.reload();
  }

  /** An app renamed or deleted from its menu (library, chat card, app header). */
  function completeAppAction(id: string, next?: Session) {
    if (!next && openedApp === id) leaveApp();
    else if (!next && appView?.id === id) closeAppView(id);
    updateSessionLifecycle(id, next);
  }

  function renderArchive(back: () => void) {
    const Archive = mobile ? ArchivedSideChats : ArchivedChatPanel;
    return <Archive revision={inventoryRevision} back={back}
      action={(session, action) => setSideAction({ session, action })} restore={async (session) => {
        const next = await api.changeSideChat(session.id, { archived: false });
        updateSessionLifecycle(session.id, next);
      }} />;
  }

  const lifecycleDialogs = <>
    {sideAction && <SideChatActionDialog key={`${sideAction.session.id}:${sideAction.action}`} {...sideAction} close={() => setSideAction(undefined)}
      complete={(next) => {
        setSideAction(undefined);
        updateSessionLifecycle(sideAction.session.id, next);
      }} />}
  </>;

  function startInMainChat(text: string, category?: GoalCategory) {
    if (isPaused() || !canStart || !mainChat) return;
    selectSession(mainChat.id);
    setGoalsOpen(false);
    setIdeasOpen(false);
    setChatStart({ id: newRequestID(), category, text, sessionID: mainChat.id });
  }

  function startGoal(category: GoalCategory, text: string) {
    startInMainChat(text, category);
  }

  async function executeIdea(id: string, selection: IdeaSelection, requestId: string) {
    if (!mainChat) throw new Error("请先读取主聊天。");
    const execution = await api.executeIdea(id, { ...selection, sessionId: mainChat.id, requestId });
    if (execution.app.id) remember(execution.app, false);
    selectSession(mainChat.id);
    setIdeasOpen(false);
  }

  function selectModel(id: string) {
    savePreference(modelKey, id);
    setPreferredModel(id);
  }

  function openSettings(page: SettingsTab, connector?: string) {
    setInitialConnector(typeof connector === "string" ? connector : undefined);
    cancelSearchOpen();
    settingsTrigger.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setSettings(page);
  }

  function selectPanel(next: Panel) {
    cancelSearchOpen();
    setPanel(next);
    setPanelOverride(true);
    setChats(false);
  }

  function openLibrary(section: LibrarySection, search = false) {
    cancelSearchOpen();
    if (section === "apps") void refreshSessions();
    leaveApp();
    setLibrary({ section, search });
    setChats(false);
    setPanelOverride(false);
  }

  function create(input: SessionCreation) {
    cancelSearchOpen();
    if (!sessionsReady) return;
    setChats(false);
    if (input.kind === "app") {
      // Like iOS, an app is started in the main chat rather than created empty.
      prefillMainChat(`帮我做一个${term.app}，用来`);
      return;
    }
    if (input.kind === "side_chat" && input.mode !== "fork") {
      activeCreation.current = undefined;
      cancelAppOpening();
      setChatStart(undefined);
      if (!splitOpen.current) showChatPage();
      setPanelOverride(false);
      const draftID = newRequestID();
      setIncomingDraft({ text: "", focus: true });
      setSelection((previous) => ({ ...previous, sideChatDraft: draftID, key: previous.key + 1 }));
      return;
    }
    setCreation({ input, workspaceKey });
  }

  function remember(session: Session, adopt = true) {
    const known = adopt ? sessions.find((item) => item.id === session.id) : undefined;
    const next = { ...(known ?? session), updatedAt: new Date().toISOString() };
    if (!next.pinned) inventory.keepDuringRead(next);
    setSessions((previous) => next.pinned ? previous.map((item) => item.id === next.id ? { ...item, updatedAt: next.updatedAt } : item)
      : [next, ...previous.filter((item) => item.id !== next.id)]);
    if (adopt && (!selected || sideChatDraft)) selectSession(session.id, true);
    if (!known && !hasMultiplexedStreams()) notifySharedChange("sessions");
  }

  function rememberChatActivity(session: Session, adopt = false, composerClosed = false) {
    if (adopt && !composerClosed) {
      newlyAcceptedSession.current = session.id;
      // The inventory can already hold a newer title or policy than the creation receipt.
      setSessions((previous) => previous.some((item) => item.id === session.id) ? previous : [session, ...previous]);
      selectSession(session.id, true);
    }
    if (composerClosed || adopt) {
      void refreshSessions();
      if (!hasMultiplexedStreams()) notifySharedChange("sessions");
      return;
    }
    remember(session, adopt);
  }

  async function rememberCreated(session: Session, request: PendingSessionCreation): Promise<"opened" | "unavailable" | "superseded"> {
    if (activeCreation.current !== request) return "superseded";
    const { input } = request;
    if (input.kind === "side_chat" && input.mode === "fork") {
      // Use an inventory read started after this receipt, which can be older than a rename, archive or delete.
      await inventory.reading()?.catch(() => undefined);
      const signal = AbortSignal.timeout(7000);
      let snapshot: SessionInventory | undefined;
      do {
        if (activeCreation.current !== request) return "superseded";
        if (signal.aborted) throw new Error("暂时无法读取旁聊，请重试。");
        try { snapshot = await readSessions(signal); }
        catch { throw new Error("暂时无法读取旁聊，请重试。"); }
      } while (snapshot && !inventory.isCurrent(snapshot));
      if (activeCreation.current !== request) return "superseded";
      if (!snapshot) throw new Error("暂时无法读取旁聊，请重试。");
      const { list } = snapshot;
      if (!list.some((item) => item.id === input.sourceSessionId && !item.archived)) return "superseded";
      if (!list.some((item) => item.id === session.id && item.kind === "side_chat" && !item.archived)) return "unavailable";
    } else {
      remember(session, false);
    }
    selectSession(session.id);
    setCreation((pending) => pending === request ? undefined : pending);
    return "opened";
  }

  const canCompose = sessionsReady && (canUseCurrent || Boolean(sideChatDraft));
  const sideChat = Boolean(sideChatDraft) || current?.kind === "side_chat";
  const sideOptions = current?.kind === "side_chat" && management
    ? <SideChatMenu key={current.id} header desktop={!mobile} session={current} action={management.action} pinMoves={management.pinMoves?.(current)} />
    : undefined;
  const primaryFeedback = !paused && primary.error && (
    <div className="flex items-center gap-2">
      <Failure message={primary.error} />
      <Button type="button" variant="glass" onClick={() => void refreshSessions()}>重试</Button>
    </div>
  );
  const creationDialog = visibleCreation && <CreateSessionDialog input={visibleCreation.input} source={current}
    close={() => setCreation((pending) => pending === visibleCreation ? undefined : pending)}
    created={(session) => rememberCreated(session, visibleCreation)} />;
  const appLoading = <div className="pointer-events-none fixed inset-x-4 bottom-[calc(84px+env(safe-area-inset-bottom))] z-40 flex justify-center">
    <div className="sprout-late rounded-full bg-card px-4 py-2 shadow-md"><Loading inline label={`正在读取${term.app}`} /></div>
  </div>;
  const activeApp = appView && (mobile ? current : desktopApp)?.id === appView.id && closedAppView !== appView.id ? appView : undefined;
  // Phones show dynamic and static apps in the workspace with the same top bar and edge gesture (R5-UI-11).
  const mobileApp = mobile ? activeApp : undefined;
  // The app's own surface is there from the first moment; its page fades in on it.
  const openingApp = mobile && !activeApp && current?.kind === "app" && closedAppView !== current.id && knownAppKind(current.id) !== "other"
    ? current.id : undefined;
  const appFeedback = appOpening && (appOpening.error ? <AlertCard title={`无法打开${term.app}`} message={appOpening.error} close={() => {
    if (!mobile) leaveApp();
    else if (appOpening.stage === "loading") setClosedAppView(appOpening.id);
    cancelAppOpening();
  }} action={{ label: "重试" }} submit={() => {
    if (appOpening.stage === "inventory") void openReferencedApp(appOpening.id);
    else void readApp(appOpening.id);
  }} /> : openingApp || desktopApp ? undefined : appLoading);
  const connectionFeedback = paused ? undefined
    : <ConnectionFeedback error={launchError} reconnect={reconnect} configure={() => openSettings("connection")} />;

  const activePage: Page = library ? "library" : page;
  /** The chat page is under another page or an open app; the side-by-side chat then stands beside that. */
  const chatCovered = activePage !== "chat" || Boolean(desktopApp);
  // The chat list belongs to the chat page.
  const drawerOpen = (chats || drawerPinned) && !chatCovered;

  function pinDrawer(pinned: boolean) {
    setDrawerPinned(pinned);
    savePreference(drawerPinKey, pinned ? "1" : "");
    if (!pinned) setChats(false);
  }

  function openPage(target: Exclude<Page, "chat" | "library">) {
    cancelSearchOpen();
    leaveApp();
    setChats(false);
    setLibrary(null);
    if (target === "goals") goalView.setCompleted(false);
    setPage(target);
  }

  /** 创建应用 off the chat page opens the side-by-side chat with the prefilled draft, so the page stays in view. */
  function createApp() {
    if (chatCovered) {
      splitOpen.current = true;
      setSplit(true);
    }
    create({ kind: "app" });
  }

  /** One entry for the Mac client's menu commands and the browser's own shortcuts (键盘快捷键). */
  function runCommand(command: NativeCommand) {
    switch (command) {
      case "chat":
        setPalette(false);
        returnToMainChat();
        showChatPage();
        break;
      case "voiceCall":
        if (nativeSurface !== "main") break;
        setPalette(false);
        setSettings(undefined);
        setShortcutsOpen(false);
        showChatPage();
        if (!canCall && mainChat && !paused) returnToMainChat();
        setOutgoingCall(canCall ? current?.id : mainChat?.id ?? "");
        break;
      case "search":
        setPalette(true);
        void refreshSessions();
        break;
      case "searchChats":
        setPalette(false);
        cancelSearchOpen();
        showChatPage();
        setChats(true);
        setDrawerSearch((value) => value + 1);
        void refreshSessions();
        break;
      case "togglePanels": {
        // ⌘. opens the chat drawer and the status panel together, or closes both.
        const open = !(drawerOpen && panelOpen);
        if (!open && drawerPinned) pinDrawer(false);
        if (open) showChatPage();
        setChats(open);
        setPanelOverride(open);
        if (open) void refreshSessions();
        break;
      }
      case "shortcuts": setShortcutsOpen(true); break;
      case "settings": openSettings("root"); break;
      case "report": openIssues(); break;
      case "help": openSettings("support"); break;
      case "feed": case "ideas": case "goals": openPage(command); break;
      case "library": openLibrary("apps"); break;
      case "createApp": createApp(); break;
      case "splitChat":
        if (chatCovered) setSplit((value) => !value);
        break;
      case "focusComposer": {
        if (chatCovered && !split) showChatPage();
        requestAnimationFrame(() => document.getElementById("message-draft")?.focus());
        break;
      }
    }
  }
  useNativeCommands(runCommand);
  useDesktopShortcuts(runCommand, !mobile && nativeSurface === "main");
  const firstPageReady = Boolean(recovery.phase || launchError || sessionsReady && (!current || !conversation.loading));
  useDragRegions([activePage, openedApp, drawerOpen, split, panelOpen, mobile]);
  useEffect(() => {
    // The launch layer (index.html, or the Mac client's own) stays until the first page has its content.
    if (!firstPageReady) return;
    announceReady();
    // Replies are laid out as Markdown and pictures are in place, so nothing moves once the messages show.
    dismissLaunch(() => Promise.all([markdownReady, picturesSettled()]));
    // Opening the first app should not wait for its code.
    const timer = window.setTimeout(() => { void loadPublishedApp(); void loadDynamicApp(); }, 1500);
    return () => window.clearTimeout(timer);
  }, [firstPageReady]);

  const workspaceProps = {
    session: current, canCompose, discussGoal: canDiscussGoal ? discussGoal : undefined, executeIdea, composerDrafts, editScheduledTask, openChat: openSourceChat, inventoryRevision,
    conversation, recovery, panel, selectPanel, closePanel: () => setPanelOverride(false), modelOverride, models, applyServiceModels,
    identity, updateIdentity: update, assistantStatus, chatStart, consumeChatStart,
    startSideChat: sideChatDraft ? startSideChat : undefined, sideChat, incomingDraft, consumeDraft: () => setIncomingDraft(undefined),
    openApp: (id: string) => void openReferencedApp(id),
    connect: (id?: string) => openSettings("connections", id), openFiles: () => openLibrary("files"), remember: rememberChatActivity,
    // Desktop: 「+」 opens the system file panel straight away; the chosen image or video then gets its confirmation sheet.
    setUtility: (kind: Utility, message?: string) => {
      if (kind === "attach" && !mobile) attachPicker.current?.click();
      else {
        if (kind === "dictate") setDictationNotice(message ?? "");
        setUtility(kind);
      }
    },
    locateTarget, onLocateSettled: consumeLocateTarget,
    voice: mobile ? undefined : voice, onCallHeroSettled: setCallHeroUp,
  };

  // The quick chat only ever talks in the main chat.
  const strayed = nativeSurface === "quick" && mainChat && (current?.id !== mainChat.id) ? mainChat.id : undefined;
  useEffect(() => { if (strayed) selectSession(strayed); }, [strayed]);

  if (nativeSurface === "quick") {
    return (
      <AssistantLook.Provider value={assistantLook}><AppAccent.Provider value={chatAccent}><AppActionsProvider sessions={sessions} complete={completeAppAction}>
        <QuickChatSurface identity={identity} status={assistantStatus} notice={quickNotice}
          chat={(sent) => !strayed && <Workspace key={workspaceKey} {...workspaceProps} setUtility={(_, message) => setQuickNotice(message ?? "")} voice={undefined} panelOpen={false} header={null} onSent={sent} />} />
      </AppActionsProvider></AppAccent.Provider></AssistantLook.Provider>
    );
  }

  if (mobile) {
    return (
      <AssistantLook.Provider value={assistantLook}><AppAccent.Provider value={chatAccent}><AppActionsProvider sessions={sessions} complete={completeAppAction}>
        <MobileWorkspace key={workspaceKey} answeredCall={answeredCall} outgoingCall={outgoingCall} callJoined={callJoined} session={current} mainChat={mainChat} sessions={sessions} sessionsReady={sessionsReady} inventoryRevision={inventoryRevision}
          goalView={goalView}
          composerDrafts={composerDrafts} discussGoal={canDiscussGoal ? discussGoal : undefined} editScheduledTask={editScheduledTask} openChat={openSourceChat}
          canCompose={canCompose} showsCall={showsCall} canCall={canCall} voiceAvailable={voiceAvailable} sideOptions={sideOptions} primaryFeedback={primaryFeedback} modelOverride={modelOverride} models={models} applyServiceModels={applyServiceModels}
          conversation={conversation} recovery={recovery} error={launchError} reconnect={reconnect} selectModel={selectModel} selectSession={selectSession} refreshSessions={refreshSessions} create={create} remember={rememberChatActivity}
          identity={identity} updateIdentity={update} assistantStatus={assistantStatus} startGoal={startGoal} startIdea={startInMainChat} executeIdea={executeIdea}
          chatStart={chatStart} consumeChatStart={consumeChatStart}
          startSideChat={sideChatDraft ? startSideChat : undefined} management={management}
          returnToMainChat={returnToMainChat} sideChat={sideChat} incomingDraft={incomingDraft}
          dynamicApp={openingApp ? {
            id: openingApp, kind: knownAppKind(openingApp) === "static" ? "static" : "dynamic", content: <AppPending />,
          } : mobileApp && {
            id: mobileApp.id,
            kind: mobileApp.kind === "publication" ? "static" : "dynamic",
            content: <Suspense fallback={<AppPending />}>
              {mobileApp.kind === "publication"
                ? <PublishedApp key={`${mobileApp.id}:${mobileApp.snapshot.version}`} publication={mobileApp.snapshot} />
                : <DynamicApp key={mobileApp.id} initial={mobileApp.snapshot} />}
            </Suspense>,
          }}
          consumeDraft={() => setIncomingDraft(undefined)} discussPost={discussPost} openApp={(id) => void openReferencedApp(id)} archive={renderArchive}
          sidebarSearch={sidebarSearch} locateTarget={locateTarget} onLocateSettled={consumeLocateTarget} drawerHandoff={mobileDrawerHandoff}
          prefillMainChat={mainChat && !paused && sessionsReady ? prefillMainChat : undefined}
          openAppChat={openAppChat} />
        {creationDialog}
        {lifecycleDialogs}
        {appFeedback}
        {incomingCard}
      <HTTPSHelp ask={mainChat && !paused && sessionsReady ? askInMainChat : undefined} />
      </AppActionsProvider></AppAccent.Provider></AssistantLook.Provider>
    );
  }

  function openAssistant() {
    // The panel lives on the chat page, so go there first from the split view and the other pages.
    showChatPage();
    selectPanel("activity");
  }

  const header = (
    <header className="@container/chat-header pointer-events-none absolute inset-x-0 top-0 z-20 flex h-[60px] min-w-0 items-center justify-between gap-2 px-3">
      {/* Desktop: the 聊天 button opens the drawer and is hidden while the drawer is open. Beside another page it leads to the chat page. */}
      {drawerOpen ? <span aria-hidden="true" /> : <ChatsButton toggle={() => {
        cancelSearchOpen();
        void refreshSessions();
        if (chatCovered) showChatPage();
        setChats(true);
      }} />}
      {/* The desktop hides the assistant at the top while the right panel is open; the panel carries it instead. */}
      {!panelOpen && <DesktopNameplate shown={placement === "top" || (placement === "corner" && voice.open)} identity={identity} status={assistantStatus} active={Boolean(current)} expanded={panelOpen}
        call={voice.open ? { open: true, expanded: voice.expanded, speaking: voice.speaking === "assistant", heroUp: callHeroUp } : undefined}
        caption={recovery.phase ? <ConnectionLabel phase={recovery.phase} /> : undefined}
        open={() => {
          if (recovery.phase) { recovery.retry(); return; }
          if (panelOpen) setPanelOverride(false);
          else openAssistant();
        }} />}
      {/* iOS `VoiceCallTrailingControl`: the phone starts the call at once and grows into hang-up, mute and resize. */}
      <HeaderControls desktop className="mt-3 self-start">
        {showsCall && <VoiceCallControl small call={voice} allowed={canCall} />}
        {callSetup.view}
        {!voice.open && sideOptions}
        {!voice.open && placement === "hidden" && !panelOpen && <AssistantDetailsButton small name={identity.name} open={openAssistant} />}
      </HeaderControls>
    </header>
  );
  const feedback = ((connectionFeedback && (!sessionsReady || launchError) && !(drawerOpen && !sessionsReady)) || primaryFeedback) && (
    <div className="absolute inset-x-0 top-16 z-10 mx-auto flex w-full max-w-3xl flex-col items-start gap-2 px-4">
      {((!sessionsReady || launchError) && !(drawerOpen && !sessionsReady)) && connectionFeedback}
      {primaryFeedback}
    </div>
  );
  const chatHeader = <>{header}{feedback}</>;
  // The chat page has the avatar itself, except where a narrow page leaves no room in its corner.
  const railAvatar = activePage === "chat" && !desktopApp && placement !== "corner" ? undefined : placement === "hidden" ? <AssistantDetailsButton name={identity.name} open={openAssistant} />
    : <RailAvatar name={identity.name || "Sprout"} open={openAssistant} />;
  const toggleSplit = () => setSplit((value) => !value);
  const pageBody = activePage === "feed" ? (
    <DesktopPage id="feed" title={term.feed} split={split} toggleSplit={toggleSplit}
      actions={<button type="button" aria-label={`编辑${term.feed}版块说明`} title={`编辑${term.feed}版块说明`}
        className="grid size-9 place-items-center rounded-full bg-black/[0.05] text-foreground hover:bg-black/[0.075] dark:bg-white/10 dark:hover:bg-white/15"
        onClick={() => feedTools.current.editPrompt?.()}><DesktopIcon name="sliders" size={20} /></button>}>
      <Suspense fallback={<FeedSkeleton />}><Feed modelOverride={modelOverride} hasTextModel={hasTextModel} sessionID={mainChat?.id} discuss={discussPost} tools={feedTools} promptInHeader desktop /></Suspense>
    </DesktopPage>
  ) : activePage === "ideas" ? (
    <DesktopPage id="ideas" title={term.idea} description={`挑一个${term.idea}交给 Sprout，它会在聊天里接着帮你做完。`} split={split} toggleSplit={toggleSplit}>
      <Suspense fallback={<IdeasSkeleton />}><Ideas canStart={canStart} start={startInMainChat} execute={executeIdea} showTitle={false} desktop /></Suspense>
    </DesktopPage>
  ) : activePage === "goals" ? (
    <DesktopPage id="goals" title={goalView.completed ? `已完成${term.goal}` : term.goal} split={split} toggleSplit={toggleSplit}
      actions={goalView.completed
        ? <Button type="button" variant="glass" className="h-9 gap-1 ps-2.5 pe-3.5" onClick={() => goalView.setCompleted(false)}><ChevronLeft aria-hidden="true" />返回{term.goal}</Button>
        : <GoalOptions view={goalView} desktop className="size-9" />}>
      <Goals sessionID={current?.id} creationSessionID={mainChat?.id} inventoryRevision={inventoryRevision} startGoal={startGoal} canStart={canStart}
        discussGoal={canDiscussGoal ? discussGoal : undefined} view={goalView} showTitle={false} />
    </DesktopPage>
  ) : activePage === "library" && library ? (
    <Library key={`${library.section}:${library.search}`} initial={library.section} search={library.search}
      current={current} sessions={sessions} create={createApp} split={split} toggleSplit={toggleSplit} select={openSession} />
  ) : null;
  /** The side-by-side chat: a column beside the page or app. Otherwise the chat has the whole width, also under an app. */
  const chatColumn = split && chatCovered;
  const appPage = desktopApp && <AppPage key={desktopApp.id} app={desktopApp} split={split} toggleSplit={toggleSplit} back={leaveApp}>
    {closedAppView === desktopApp.id ? undefined : !activeApp ? <AppPending /> : <Suspense fallback={<AppPending />}>
      {activeApp.kind === "publication" ? <PublishedApp key={activeApp.snapshot.version} publication={activeApp.snapshot} />
        : <DynamicApp initial={activeApp.snapshot} />}
    </Suspense>}
  </AppPage>;

  return (
    <AvatarStageProvider avatar={identity.avatar} status={assistantStatus}>
    <AssistantLook.Provider value={assistantLook}><AppAccent.Provider value={chatAccent}><AppActionsProvider sessions={sessions} complete={completeAppAction}>
    <div className="relative flex h-dvh min-h-0 w-full min-w-0 overflow-hidden bg-background font-sans text-base text-foreground">
      <Rail page={activePage} avatar={railAvatar}
        chat={() => runCommand("chat")} search={() => runCommand("search")} library={() => openLibrary("apps")}
        feed={() => openPage("feed")} ideas={() => openPage("ideas")} goals={() => openPage("goals")}
        apps={sessions.filter((item) => item.kind === "app" && !item.archived)} app={desktopApp?.id} openApp={openApp}
        createApp={sessionsReady && mainChat && !paused ? createApp : undefined}
        openSettings={() => openSettings("root")} openShortcuts={() => setShortcutsOpen(true)}
        updatesReady={sessionsReady && !paused} openUpdates={() => openSettings("connection")} />
      {drawerOpen && <ChatDrawer pinned={drawerPinned} setPinned={pinDrawer} focusSearch={drawerSearch > 0} key={`drawer-${drawerSearch}`}
        sessions={sessions} mainChatID={mainChat?.id} current={current?.id}
        sessionFeedback={!sessionsReady ? connectionFeedback : undefined}
        onSelect={selectSession} onCreate={create} onClose={() => { cancelSearchOpen(); setChats(false); }} management={management}
        search={sidebarSearch} archive={renderArchive} />}
      {/* A click beside an unpinned chat list closes it. On the click, not the press: closing moves what was pressed. */}
      <div className="relative flex min-w-0 flex-1" onClickCapture={drawerOpen && !drawerPinned ? () => setChats(false) : undefined}>
        {(activePage === "chat" || split) && <div data-testid={chatColumn ? "split-chat" : undefined} inert={chatCovered && !split}
          className={cn("relative flex min-w-0", chatColumn
            ? "w-[clamp(360px,45%,480px)] shrink-0 border-e border-border motion-safe:animate-[sprout-split-in_200ms_cubic-bezier(.15,1,.4,1)]" : "flex-1")}>
          <Workspace key={workspaceKey} {...workspaceProps} panelOpen={panelOpen && !chatCovered} header={chatCovered && !split ? null : chatHeader} />
          {placement === "corner" && !chatCovered && !panelOpen && !voice.open && <CornerAvatar name={identity.name || "Sprout"} open={openAssistant} />}
        </div>}
        {(pageBody || appPage) && <div className={cn(pageBody || chatColumn ? "relative flex min-w-0 flex-1" : "absolute inset-0")}>
          {pageBody && <div className="flex min-w-0 flex-1" inert={Boolean(appPage)}>{pageBody}</div>}
          {appPage && <div className="absolute inset-0 z-[22]">{appPage}</div>}
        </div>}
      </div>
      <SearchPalette shown={palette} sessions={sessions} mainChatID={mainChat?.id} search={messageSearch} opening={searchOpening} notice={searchNotice}
        open={(hit) => void openSearchHit(hit, () => setPalette(false))} close={() => { cancelSearchOpen(); setPalette(false); }}
        select={openSession} />
      {shortcutsOpen && <ShortcutsDialog close={() => setShortcutsOpen(false)} />}
      <input ref={attachPicker} type="file" accept="image/png,image/jpeg,video/mp4,.mp4" className="hidden" aria-hidden="true" tabIndex={-1}
        onChange={(event) => {
          const file = event.currentTarget.files?.[0];
          event.currentTarget.value = "";
          if (file) setDesktopAttach((previous) => ({ file, video: file.type === "video/mp4" || /\.mp4$/i.test(file.name), key: (previous?.key ?? 0) + 1 }));
        }} />
      {desktopAttach && <div className="fixed start-1/2 bottom-28 z-50 -translate-x-1/2">
        {desktopAttach.video
          ? <ChatVideoImport key={desktopAttach.key} sessionID={current?.id} initialFile={desktopAttach.file} onImported={() => setDesktopAttach(undefined)} />
          : <ImageImport key={desktopAttach.key} sessionID={current?.id} attachToChat initialFile={desktopAttach.file} onImported={() => setDesktopAttach(undefined)} />}
      </div>}
      {creationDialog}
      {lifecycleDialogs}
      {appFeedback}
      {incomingCard}
      <HTTPSHelp ask={mainChat && !paused && sessionsReady ? askInMainChat : undefined} />
      {utility && <UtilityDialog kind={utility} sessionID={current?.id} description={utility === "dictate" ? dictationNotice : undefined} close={() => setUtility(null)} openFiles={() => openLibrary("files")} />}
      {settings && <SettingsScreen desktop initial={settings} initialConnector={initialConnector} session={current} modelOverride={modelOverride} models={models} applyServiceModels={applyServiceModels} conversationConnected={conversation.connected}
        identity={identity} updateIdentity={update} selectModel={selectModel} close={() => setSettings(undefined)}
        returnFocus={() => settingsTrigger.current?.focus({ preventScroll: true })} />}
    </div>
    </AppActionsProvider></AppAccent.Provider></AssistantLook.Provider>
    </AvatarStageProvider>
  );
}

/**
 * The assistant's round button at the bottom end of the chat page, level with the composer. It needs the margin beside
 * the 768 pt chat column; in a narrower page the avatar stays on the rail.
 */
function CornerAvatar({ name, open }: { name: string; open: () => void }) {
  const probe = useRef<HTMLSpanElement>(null);
  const [fits, setFits] = useState(false);
  useLayoutEffect(() => {
    const page = probe.current?.parentElement;
    if (!page) return;
    const measure = () => setFits(page.clientWidth >= 768 + 2 * 96);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(page);
    return () => observer.disconnect();
  }, []);
  return <><span ref={probe} hidden />
    {fits && <button type="button" aria-label={`${name}：助理面板`} title={name} aria-haspopup="dialog" onClick={open} data-testid="desktop-corner-avatar"
      className={cn(glassSurface, glassPress, "absolute end-5 bottom-4 z-10 grid size-16 place-items-center rounded-full outline-offset-2 focus-visible:outline-2 focus-visible:outline-ring")}>
      <AvatarStage id="corner" variant="corner" className="size-14" />
    </button>}
  </>;
}

/** The desktop rail top on pages other than chat: the shared avatar sits here unless the side-by-side chat holds it. */
function RailAvatar({ name, open }: { name: string; open: () => void }) {
  const active = useAvatarStageActive("rail");
  return (
    <Button type="button" variant="quiet" aria-label={`${name}：打开状态面板`} title={name} tabIndex={active ? undefined : -1} aria-hidden={active ? undefined : true}
      className={cn("size-10 rounded-full p-0 hover:bg-transparent", !active && "pointer-events-none")} onClick={open}>
      <AvatarStage id="rail" variant="rail" className="size-full" />
    </Button>
  );
}

