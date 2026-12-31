import { assistantStatusPath, base, browserNetworkFailure, ConnectionError, downloadDocument, fetchAPI, json, list, newRequestID, request, sessionPath } from "./http.ts";
import type { ResetCursor } from "@/features/settings/assistant-reset";
import type { UserTimeZone } from "@/features/settings/user-time-zone";
import type {
  Approval,
  ApprovalDecision,
  ApprovalList,
  Artifact,
  ArtifactPDFCapability,
  AssistantStatus,
  AvatarClip,
  BrowserAction,
  BrowserCookieStatus,
  BrowserGrants,
  BrowserPage,
  BrowserRun,
  BrowserRecords,
  BrowserRunList,
  BrowserStreamMode,
  ChatWidget,
  Connector,
  ConnectorAccount,
  ConnectorConnectInfo,
  ConnectorMethodPermissionMode,
  ConnectorMethodPermissions,
  ConnectorScopeStatus,
  ConnectorSignIn,
  FeedPage,
  FeedPost,
  FeedPreferences,
  FeedReaction,
  FeedRun,
  FeedSchedule,
  FeedStatus,
  FeedWireBatch,
  FollowupSettings,
  Goal,
  HTTPSStatus,
  GoalCategory,
  GoalEntry,
  GoalIntent,
  GoalMetadata,
  GoalReferenceTarget,
  GoalSnapshot,
  GoalStatus,
  IdeaDetail,
  IdeaExecution,
  IdeaSelection,
  MailboxBind,
  MailboxDecision,
  MailboxPage,
  MailboxPatch,
  MailboxSignup,
  MailboxState,
  MailboxThread,
  IdeaSummary,
  Identity,
  IdentityFields,
  ImageCapability,
  Message,
  MessageChannel,
  MessageReaction,
  MessageSearchHit,
  ReplyInput,
  ModelAccountChange,
  ModelAccountDraft,
  ModelQuota,
  ModelUsage,
  Onboarding,
  OwnerGoalSnapshot,
  PermissionCategory,
  PermissionInventory,
  PermissionSnapshot,
  PersonaDocument,
  PersonaDocumentID,
  PublicSearchRule,
  PublicSearchScope,
  ScheduledTaskDirectory,
  ServiceModelRole,
  ModelSelection,
  RuntimeModel,
  AssignedModelRole,
  LocalSpeech,
  ServiceModelSettings,
  Session,
  SessionChange,
  SessionCreation,
  SignInState,
  SiteRule,
  Skill,
  SkinDirectory,
  AppPublication,
  SpeechCapabilities,
  Sticker,
  StickerChange,
  StickerSource,
  Task,
  TaskInput,
  TaskRun,
  UploadCapabilities,
  VideoCapability,
  VideoImportInput,
  IncomingCall,
  VoiceCall,
  VoiceCapabilities,
  VoiceCatalog,
  VoiceCurrent,
  Watcher,
  WatcherDetail,
  WebNotificationStatus,
  WebNotificationTarget,
  WidgetState,
  Work,
  UpdateMode,
  UpdateStatus,
} from "./types.ts";

export * from "./types.ts";
export * from "./streams.ts";
export { APIError, browserNetworkFailure, ConnectionError, isConnectionFailure, newRequestID, request } from "./http.ts";

/** A browser run `reason`: network failures in words, other stable codes as a general failure, sentences as written. */
const disconnected = "浏览器连接已断开，可以让助理重新打开。";
const browserEndings: Record<string, string | undefined> = {
  browser_exited: disconnected, daemon_stopped: disconnected, unavailable: disconnected, window_unavailable: disconnected,
  window_expired: "窗口打开时间过长，已自动关闭。",
  work_completed: "任务完成后已自动关闭。",
};

export function browserReasonText(reason: string) {
  return browserNetworkFailure(reason) ?? browserEndings[reason] ?? (/^[a-z][a-z0-9_:]*$/.test(reason) ? "浏览器操作未能完成。" : reason);
}

function publicationPath(id: string) {
  return `/apps/${encodeURIComponent(id)}/publication`;
}

function embeddedPublicationPath(id: string, version: string) {
  return `${publicationPath(id)}/${encodeURIComponent(version)}/preview?embed=1`;
}

function personaDocumentPath(id: PersonaDocumentID) {
  return "/assistant/persona/documents/" + id;
}

function widgetPath(sessionID: string, id: string) {
  return `${sessionPath(sessionID)}/widgets/${encodeURIComponent(id)}`;
}

function voiceCallPath(sessionID: string, callID: string) {
  return `${sessionPath(sessionID)}/voice/calls/${encodeURIComponent(callID)}`;
}

function sessionQuery(sessionID: string) {
  return `?sessionId=${encodeURIComponent(sessionID)}`;
}

function goalsPath(sessionID: string, goalID?: string) {
  return `${sessionPath(sessionID)}/goals${goalID === undefined ? "" : `/${encodeURIComponent(goalID)}`}`;
}

function artifactPath(sessionID: string, artifactID: string) {
  return `${sessionPath(sessionID)}/artifacts/${encodeURIComponent(artifactID)}`;
}

function taskPath(id: string) {
  return `/tasks/${encodeURIComponent(id)}`;
}

function browserPath(sessionID: string, runID?: string) {
  return `${sessionPath(sessionID)}/browser-runs${runID === undefined ? "" : `/${encodeURIComponent(runID)}`}`;
}

function connectorPath(id: string) {
  return `/connectors/${encodeURIComponent(id)}`;
}

export const api = {
  permissions: (signal?: AbortSignal) => request<PermissionSnapshot>("/permissions", { signal, cache: "no-store" }),
  permissionInventory: (category: PermissionCategory, signal?: AbortSignal) =>
    request<PermissionInventory>(`/permissions/${encodeURIComponent(category)}`, { signal, cache: "no-store" }),
  changePermissionDefaults: (revision: number, defaults: Partial<PermissionSnapshot["defaults"]>) =>
    request<void>("/permissions/defaults", json("PATCH", { ...defaults, revision })),
  browserGrants: (sessionID: string, signal?: AbortSignal) =>
    request<BrowserGrants>(`/permissions/browser-grants?sessionId=${encodeURIComponent(sessionID)}`, { signal, cache: "no-store" }),
  revokeBrowserGrant: (id: string, sessionID: string, revision: number) =>
    request<void>(`/permissions/browser-grants/${encodeURIComponent(id)}`, json("DELETE", { sessionId: sessionID, revision })),
  /** Sent once and never repeated automatically. */
  avatarMotion: (candidateID: string, signal?: AbortSignal) =>
    request<{ states: AvatarClip[] }>(`/assistant/avatar/candidates/${encodeURIComponent(candidateID)}/motion`, { signal, cache: "no-store" }),
  resetAssistant: () => request<ResetCursor & { ok: boolean }>("/server/reset", json("POST", {})),
  userTimeZone: (signal?: AbortSignal) => request<UserTimeZone>("/user/time-zone", { signal, cache: "no-store" }),
  changeUserTimeZone: (timeZone: string, revision: number, signal?: AbortSignal) =>
    request<UserTimeZone>("/user/time-zone", { ...json("PUT", { timeZone, revision }), signal }),
  changeExecRule: (revision: number, mode: "ask" | "deny") =>
    request<void>("/permissions/exec", json("PUT", { revision, mode })),
  changeWebsiteRule: (id: string, revision: number, mode: SiteRule) =>
    request<void>(`/permissions/overrides/${encodeURIComponent(id)}`, json("PUT", { revision, mode })),
  changePublicSearchRule: (scope: PublicSearchScope, revision: number, mode: PublicSearchRule) => {
    const id = encodeURIComponent(scope.id);
    const path = scope.category === "tasks" ? `tasks/${encodeURIComponent(scope.appId)}/${id}` : `apps/${id}`;
    return request<void>(`/permissions/${path}/public-search`, json("PUT", { revision, mode }));
  },
  resetPermissions: (revision: number) => request<void>("/permissions/reset", json("POST", { revision })),
  /** The approvals of one chat, or of every chat. */
  approvals: ({ sessionID, cursor, signal }: { sessionID?: string; cursor?: string; signal?: AbortSignal }) => {
    const query = new URLSearchParams({ ...(sessionID && { sessionId: sessionID }), ...(cursor && { cursor }) });
    return request<ApprovalList>(`/approvals?${query}`, { signal, cache: "no-store" });
  },
  decideApproval: (id: string, sessionID: string, revision: number, decision: ApprovalDecision) =>
    request<Approval>(`/approvals/${encodeURIComponent(id)}/decision`, json("POST", { sessionId: sessionID, revision, decision })),
  /** The panel stream's position, read before a list that carries none of its own. */
  panelSeq: async (signal?: AbortSignal) => (await request<{ seq: number }>("/activity?limit=1", { signal, cache: "no-store" })).seq,
  mailbox: (signal?: AbortSignal) => request<MailboxState>("/assistant/mailbox", { signal, cache: "no-store" }),
  bindMailbox: (input: MailboxBind) => request<MailboxState>("/assistant/mailbox", json("POST", input)),
  signUpMailbox: (input: MailboxSignup) => request<MailboxState>("/assistant/mailbox/signup", json("POST", input)),
  verifyMailbox: (code: string) => request<MailboxState>("/assistant/mailbox/signup/verify", json("POST", { code })),
  resendMailboxCode: () => request<MailboxState>("/assistant/mailbox/signup/resend", json("POST")),
  cancelMailboxSignup: () => request<void>("/assistant/mailbox/signup", json("DELETE")),
  updateMailbox: (input: MailboxPatch) => request<MailboxState>("/assistant/mailbox", json("PATCH", input)),
  unbindMailbox: () => request<void>("/assistant/mailbox", json("DELETE")),
  mailThreads: (cursor?: string, signal?: AbortSignal) =>
    request<MailboxPage>(`/assistant/mailbox/threads?${new URLSearchParams({ limit: "30", ...(cursor && { cursor }) })}`, { signal, cache: "no-store" }),
  mailThread: (id: string, signal?: AbortSignal) =>
    request<MailboxThread>(`/assistant/mailbox/threads/${encodeURIComponent(id)}`, { signal, cache: "no-store" }),
  retryMail: (thread: string, message: string) =>
    request<void>(`/assistant/mailbox/threads/${encodeURIComponent(thread)}/messages/${encodeURIComponent(message)}/retry`, json("POST")),
  decideMail: (thread: string, approval: string, input: MailboxDecision) =>
    request<void>(`/assistant/mailbox/threads/${encodeURIComponent(thread)}/approvals/${encodeURIComponent(approval)}/decision`, json("POST", input)),
  skins: (signal?: AbortSignal) => request<SkinDirectory>("/skins", { signal }),
  selectSkin: (input: { revision: number; skinId?: string; bubbleSource?: string }) => request<SkinDirectory>("/skins/current", json("PUT", input)),
  identity: (signal?: AbortSignal) => request<Identity>("/assistant/identity", { signal }),
  updateIdentity: (input: Partial<IdentityFields>) => request<Identity>("/assistant/identity", json("PUT", input)),
  personaDocument: (id: PersonaDocumentID, signal?: AbortSignal) => request<PersonaDocument>(personaDocumentPath(id), {
    signal, cache: "no-store", mode: "same-origin", redirect: "error",
  }),
  savePersonaDocument: (id: PersonaDocumentID, markdown: string, version: string, signal?: AbortSignal) =>
    request<PersonaDocument>(personaDocumentPath(id), {
      ...json("PUT", { markdown, version }), signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
    }),
  personaDocumentRaw: (id: PersonaDocumentID, signal?: AbortSignal) =>
    downloadDocument(personaDocumentPath(id) + "/raw", "text/markdown", signal),
  personaDocumentPDF: (id: PersonaDocumentID, signal?: AbortSignal) =>
    downloadDocument(personaDocumentPath(id) + "/pdf", "application/pdf", signal),
  updateAvatar: (body: FormData) => request<Identity>("/assistant/avatar", { method: "PUT", body }),
  updateWorkingAvatar: (body: FormData) => request<Identity>("/assistant/avatar/working", { method: "PUT", body }),
  voiceCatalog: (signal?: AbortSignal) => request<VoiceCatalog>("/voice/catalog", { signal, cache: "no-store" }),
  voiceCapabilities: (signal?: AbortSignal) => request<VoiceCapabilities>("/voice/capabilities", { signal, cache: "no-store" }),
  selectVoice: (voiceId: string | null) => request<VoiceCurrent>("/voice/current", json("PUT", { voiceId })),
  startVoiceCall: (sessionID: string, id: string) => request<{ call: VoiceCall; mediaToken?: string; mediaTokenExpiresAt?: string }>(
    sessionPath(sessionID) + "/voice/calls", json("POST", { id, mode: "vad" })),
  /** A call the assistant is making to the user. Answering joins it: the reply is what dialing would return. */
  incomingCall: (id: string) => request<IncomingCall>(`/voice/incoming/${encodeURIComponent(id)}`, { cache: "no-store" }),
  answerIncomingCall: (id: string) => request<{ call: VoiceCall; mediaToken?: string }>(`/voice/incoming/${encodeURIComponent(id)}/answer`, json("POST")),
  declineIncomingCall: (id: string) => request<IncomingCall>(`/voice/incoming/${encodeURIComponent(id)}/decline`, json("POST")),
  voiceCall: (sessionID: string, id: string, signal?: AbortSignal) => request<VoiceCall>(voiceCallPath(sessionID, id), { signal, cache: "no-store" }),
  endVoiceCall: (sessionID: string, id: string, signal?: AbortSignal) =>
    request<VoiceCall>(voiceCallPath(sessionID, id) + "/end", { method: "POST", keepalive: true, signal }),
  voiceCallStreamPath: (sessionID: string, id: string) => base + voiceCallPath(sessionID, id) + "/stream",
  updateStatus: (signal?: AbortSignal) => request<UpdateStatus>("/server/update", { signal, cache: "no-store" }),
  checkUpdate: (signal?: AbortSignal) => request<UpdateStatus>("/server/update/check", { method: "POST", signal, cache: "no-store" }),
  /** Accepted only means started: the service restarts, and `lastResult` tells how it ended. */
  applyUpdate: () => request<UpdateStatus>("/server/update/apply", json("POST", {})),
  setUpdateMode: (mode: UpdateMode) => request<UpdateStatus>("/server/update", json("PATCH", { mode })),
  https: (signal?: AbortSignal) => request<HTTPSStatus>("/server/https", { signal, cache: "no-store" }),
  speechCapabilities: (signal?: AbortSignal) => request<SpeechCapabilities>("/speech/capabilities", { signal, cache: "no-store" }),
  transcribeSpeech: (sessionID: string, pcm: Blob, signal?: AbortSignal) => request<{ text: string }>(
    sessionPath(sessionID) + "/speech/transcriptions",
    { method: "POST", headers: { "Content-Type": "application/octet-stream" }, body: pcm, signal, cache: "no-store" }),
  speechTranscriptionStreamPath: (sessionID: string) => base + sessionPath(sessionID) + "/speech/transcriptions/stream",
  models: (signal?: AbortSignal) => list<string>("/models", signal),
  browserCookies: (signal?: AbortSignal) => request<BrowserCookieStatus>("/browser/cookies", { signal, cache: "no-store" }),
  clearBrowserCookies: () => request<{ clearedAt: string }>("/browser/cookies", { method: "DELETE", mode: "same-origin", redirect: "error" }),
  webNotifications: (subscriptionID?: string, signal?: AbortSignal) => request<WebNotificationStatus>(
    "/web/notifications" + (subscriptionID ? `?${new URLSearchParams({ subscriptionId: subscriptionID })}` : ""), { signal, cache: "no-store" }),
  saveWebNotificationSubscription: (id: string, subscription: { endpoint: string; keys: { p256dh: string; auth: string } }, enabled: boolean) =>
    request<void>(`/web/notifications/subscriptions/${encodeURIComponent(id)}`, json("PUT", { ...subscription, enabled })),
  deleteWebNotificationSubscription: (id: string) =>
    request<void>(`/web/notifications/subscriptions/${encodeURIComponent(id)}`, { method: "DELETE" }),
  webNotificationTarget: (id: string, notificationID: string) => request<WebNotificationTarget>(
    `/web/notifications/subscriptions/${encodeURIComponent(id)}/${encodeURIComponent(notificationID)}`, { cache: "no-store" }),
  serviceModelSettings: (signal?: AbortSignal) => request<ServiceModelSettings>("/models/settings", { signal, cache: "no-store" }),
  refreshServiceModels: (signal?: AbortSignal) => request<ServiceModelSettings>("/models/refresh", {
    method: "POST", signal, cache: "no-store", mode: "same-origin", redirect: "error",
  }),
  setServiceModel: (role: ServiceModelRole, revision: number, providerId: string, modelId: string, signal?: AbortSignal) =>
    request<ServiceModelSettings>("/models/roles/" + role, {
      ...json("PATCH", { providerId, modelId, revision }), signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
    }),
  /** The settings with every runtime on the service's computer; checking them can take several seconds. */
  serviceRuntimes: (refresh: boolean, signal?: AbortSignal) => request<ServiceModelSettings>("/models/" + (refresh ? "refresh" : "settings") + "?runtimes=1",
    refresh ? { method: "POST", signal, cache: "no-store", mode: "same-origin", redirect: "error" } : { signal, cache: "no-store" }),
  serviceRuntimeModel: (runtime: string, model: string, signal?: AbortSignal) => request<RuntimeModel>(
    `/models/runtimes/${encodeURIComponent(runtime)}?modelId=${encodeURIComponent(model)}`, { signal, cache: "no-store" }),
  /** Replaces the role's whole selection; an empty one follows the parent role. */
  assignServiceModel: (role: AssignedModelRole, revision: number, assignment: ModelSelection, signal?: AbortSignal) =>
    request<ServiceModelSettings>("/models/roles/" + role, {
      ...json("PATCH", { revision, assignment }), signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
    }),
  localSpeech: (signal?: AbortSignal) => request<LocalSpeech>("/models/local-speech", { signal, cache: "no-store" }),
  retryLocalSpeech: (revision: number, signal?: AbortSignal) => request<LocalSpeech>("/models/local-speech/retry", {
    ...json("POST", { revision }), signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
  }),
  deleteLocalSpeech: (revision: number, signal?: AbortSignal) => request<LocalSpeech>("/models/local-speech?revision=" + revision, {
    method: "DELETE", signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
  }),
  setSpeechVocabulary: (revision: number, vocabulary: string[], signal?: AbortSignal) => request<LocalSpeech>("/models/local-speech/vocabulary", {
    ...json("PUT", { revision, vocabulary }), signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
  }),
  addModelAccount: (draft: ModelAccountDraft, signal?: AbortSignal) => request<ModelAccountChange>("/models/accounts", {
    ...json("POST", draft), signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
  }),
  replaceModelAccountKey: (id: string, revision: number, apiKey: string, signal?: AbortSignal) =>
    request<ModelAccountChange>("/models/accounts/" + encodeURIComponent(id) + "/key", {
      ...json("PUT", { revision, apiKey }), signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
    }),
  deleteModelAccount: (id: string, revision: number, signal?: AbortSignal) =>
    request<{ settings: ServiceModelSettings }>("/models/accounts/" + encodeURIComponent(id) + "?revision=" + revision, {
      method: "DELETE", signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
    }),
  modelUsage: (days: 7 | 30, signal?: AbortSignal) => request<ModelUsage>("/models/usage?days=" + days, { signal, cache: "no-store" }),
  modelQuota: (id: string, refresh: boolean, signal?: AbortSignal) =>
    request<ModelQuota>("/models/accounts/" + encodeURIComponent(id) + "/quota" + (refresh ? "?refresh=1" : ""), { signal, cache: "no-store" }),
  sessions: (signal?: AbortSignal) => list<Session>("/sessions", signal),
  primarySession: (signal?: AbortSignal) => request<Session>("/sessions/primary", { signal, cache: "no-store" }),
  ensurePrimarySession: (signal?: AbortSignal) => request<Session>("/sessions/primary", { method: "PUT", signal }),
  onboarding: (signal?: AbortSignal) => request<Onboarding>("/onboarding", { signal, cache: "no-store" }),
  startOnboarding: (input: { locale: string; timezone: string }, signal?: AbortSignal) =>
    request<Onboarding>("/onboarding/start", { ...json("POST", { variant: "conversational", ...input }), signal }),
  /** Runs the first chat on an agent of the service's computer; the service sets the other roles from it. */
  setOnboardingModel: (revision: number, runtime: string, signal?: AbortSignal) => request<ServiceModelSettings>("/onboarding/models", {
    ...json("POST", { revision, runtime }), signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
  }),
  retryOnboarding: (workId: string, signal?: AbortSignal) =>
    request<Onboarding>("/onboarding/retry", { ...json("POST", { workId }), signal }),
  archivedSideChats: (signal?: AbortSignal) => list<Session>("/sessions?kind=side_chat&view=archived", signal),
  firstSideMessage: (id: string, input: { requestId: string; text: string; model?: string; mode?: "fresh" | "fork"; sourceSessionId?: string; sourceMessageId?: string; attachments?: string[]; stickerId?: string }) =>
    request<{ session: Session; work: Work }>(sessionPath(id) + "/first-message", json("POST", input)),
  changeSideChat: (id: string, input: SessionChange) => request<Session>(sessionPath(id), json("PATCH", input)),
  movePinnedSideChat: (id: string, input: { beforeChatId: string } | { afterChatId: string }) =>
    request<void>(sessionPath(id) + "/pin-position", json("PATCH", input)),
  deleteSideChat: (id: string) => request<void>(sessionPath(id), { method: "DELETE" }),
  createSession: (input: SessionCreation) => request<Session>("/sessions", json("POST", input)),
  assistantStatus: (id: string, signal?: AbortSignal) => request<AssistantStatus>(assistantStatusPath(id), { signal, cache: "no-store" }),
  browserRuns: (id: string, signal?: AbortSignal) => request<BrowserRunList>(browserPath(id), { signal, cache: "no-store" }),
  browserRecords: (signal?: AbortSignal) => request<BrowserRecords>("/browser/runs", { signal, cache: "no-store" }),
  browserRun: (id: string, runID: string, signal?: AbortSignal) => request<BrowserRun>(browserPath(id, runID), { signal, cache: "no-store" }),
  /** A blank window of the cloud browser, driven by the user. The same `id` never opens a second one. */
  openBrowser: (id: string, runID: string, signal?: AbortSignal) =>
    request<{ run: BrowserRun }>(browserPath(id), { ...json("POST", { id: runID }), signal }),
  browserPreview: async (id: string, runID: string, signal?: AbortSignal) =>
    (await fetchAPI(browserPath(id, runID) + "/preview", { signal, cache: "no-store" })).blob(),
  browserFrame: async (id: string, runID: string, viewerID: string, signal?: AbortSignal) => {
    const response = await fetchAPI(browserPath(id, runID) + `/preview?interactive=1&viewerId=${encodeURIComponent(viewerID)}`, { signal, cache: "no-store" });
    const side = (name: string) => Number(response.headers.get(`X-Sprout-Frame-${name}`)) || undefined;
    // Width and height are CSS pixels, the unit of input coordinates; the picture may hold a multiple.
    return { png: await response.blob(), frameId: response.headers.get("X-Sprout-Frame-Id") ?? undefined, width: side("Width"), height: side("Height") };
  },
  browserAction: (id: string, runID: string, input: BrowserAction, signal?: AbortSignal) =>
    request<{ run: BrowserRun; page?: BrowserPage }>(browserPath(id, runID) + "/actions", { ...json("POST", input), signal }),
  browserStreamTicket: (id: string, runID: string, mode: BrowserStreamMode, signal: AbortSignal, focusedInput = false, viewport?: { width: number; height: number }) =>
    request<{ ticket: string; expiresAt: string }>(browserPath(id, runID) + "/stream-tickets", {
      ...json("POST", { mode, ...(focusedInput && mode === "control" ? { focusedInput: true } : {}), viewport }),
      signal, mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
    }),
  browserStreamPath: (id: string, runID: string) => base + browserPath(id, runID) + "/stream",
  messages: (id: string, signal?: AbortSignal, limit?: number) => {
    const query = limit === undefined ? "" : `?limit=${encodeURIComponent(String(limit))}`;
    return list<Message>(sessionPath(id) + "/messages" + query, signal);
  },
  messagesPage: async (id: string, signal?: AbortSignal, limit?: number): Promise<{ messages: Message[]; eventCursor?: number }> => {
    const query = limit === undefined ? "" : `?limit=${encodeURIComponent(String(limit))}`;
    const response = await fetchAPI(sessionPath(id) + "/messages" + query, { signal });
    const header = response.headers.get("X-Sprout-Event-Cursor");
    const parsed = header !== null && /^\d+$/.test(header) ? Number(header) : undefined;
    const eventCursor = parsed !== undefined && Number.isSafeInteger(parsed) ? parsed : undefined;
    try {
      const messages = await response.json() as Message[];
      return { messages, eventCursor };
    } catch (error) {
      if (error instanceof TypeError && !signal?.aborted) throw new ConnectionError("Sprout 服务连接已中断。", { cause: error });
      throw error;
    }
  },
  /** The history window that contains `messageID`. */
  messagesAround: (id: string, messageID: string, signal?: AbortSignal, limit?: number) => {
    const params = new URLSearchParams({ around: messageID });
    if (limit !== undefined) params.set("limit", String(limit));
    return list<Message>(`${sessionPath(id)}/messages?${params}`, signal);
  },
  searchMessages: (query: string, signal?: AbortSignal, limit = 30) =>
    list<MessageSearchHit>(`/messages/search?q=${encodeURIComponent(query)}&limit=${limit}`, signal),
  /** Deletes the user's own message. The service records `message.deleted` for every client. */
  deleteMessage: (sessionID: string, messageID: string, signal?: AbortSignal) =>
    request<void>(`${sessionPath(sessionID)}/messages/${encodeURIComponent(messageID)}`, { method: "DELETE", signal }),
  messageReaction: (sessionID: string, messageID: string, emoji: string, signal?: AbortSignal) =>
    request<{ reactions: MessageReaction[] }>(`${sessionPath(sessionID)}/messages/${encodeURIComponent(messageID)}/reaction`,
      { ...json("PUT", { emoji }), signal }),
  widgetShellURL: base + "/widgets/shell",
  widget: (session: string, id: string, signal?: AbortSignal) =>
    request<ChatWidget>(widgetPath(session, id), { signal, cache: "no-store" }),
  widgetState: (session: string, id: string, signal?: AbortSignal) =>
    request<WidgetState>(widgetPath(session, id) + "/state", { signal, cache: "no-store" }),
  saveWidgetState: (session: string, id: string, next: WidgetState, signal?: AbortSignal) =>
    request<WidgetState>(widgetPath(session, id) + "/state", { ...json("PUT", next), signal }),
  fileURL: (id: string, path: string) => base + sessionPath(id) + "/files?path=" + encodeURIComponent(path),
  artifacts: (id: string, signal?: AbortSignal) => list<Artifact>(sessionPath(id) + "/artifacts", signal),
  artifact: (sessionID: string, id: string, signal?: AbortSignal) => request<Artifact>(artifactPath(sessionID, id), { signal, cache: "no-store" }),
  artifactCapabilities: (signal?: AbortSignal) => request<{ image?: ImageCapability; video?: VideoCapability; pdf?: ArtifactPDFCapability }>(
    "/artifacts/capabilities", { signal, cache: "no-store" }),
  artifactURL: (sessionID: string, artifactID: string, thumbnail = false) => base + artifactPath(sessionID, artifactID) + (thumbnail ? "/thumbnail" : "/content"),
  /** A video's picture at a second, or its cover. */
  quotedPictureURL: (sessionID: string, artifactID: string, time?: number) =>
    base + artifactPath(sessionID, artifactID) + "/thumbnail" + (time === undefined ? "" : `?time=${time.toFixed(1)}`),
  artifactPDF: (sessionID: string, artifactID: string, signal?: AbortSignal) =>
    downloadDocument(artifactPath(sessionID, artifactID) + "/pdf", "application/pdf", signal),
  importImage: (sessionID: string, input: Omit<VideoImportInput, "thumbnail">, signal?: AbortSignal) => {
    const body = new FormData();
    body.set("requestId", input.requestId);
    body.set("file", input.file);
    if (input.attachToChat) body.set("attachToChat", "true");
    if (input.caption) body.set("caption", input.caption);
    return request<{ artifact: Artifact; messageId?: string }>(sessionPath(sessionID) + "/artifacts/images", { method: "POST", body, signal });
  },
  importVideo: (sessionID: string, input: VideoImportInput, signal?: AbortSignal) => {
    const body = new FormData();
    body.set("requestId", input.requestId);
    body.set("file", input.file);
    if (input.thumbnail) body.set("thumbnail", input.thumbnail);
    if (input.attachToChat) body.set("attachToChat", "true");
    if (input.caption) body.set("caption", input.caption);
    return request<{ artifact: Artifact; messageId?: string }>(sessionPath(sessionID) + "/artifacts/videos", { method: "POST", body, signal });
  },
  uploadCapabilities: (signal?: AbortSignal) => request<UploadCapabilities>("/uploads/capabilities", { signal, cache: "no-store" }),
  /** Stages one attachment; the message that carries it names the returned id. The same `requestId` is stored once. */
  upload: (input: { requestId: string; file: File; thumbnail?: File }, signal?: AbortSignal) => {
    const body = new FormData();
    body.set("requestId", input.requestId);
    body.set("file", input.file);
    if (input.thumbnail) body.set("thumbnail", input.thumbnail);
    return request<{ id: string }>("/uploads", { method: "POST", body, signal });
  },
  deleteUpload: (id: string) => request<void>(`/uploads/${encodeURIComponent(id)}`, { method: "DELETE" }),
  deleteArtifact: (sessionID: string, artifactID: string) => request<void>(artifactPath(sessionID, artifactID), { method: "DELETE" }),
  goals: (session: string, signal?: AbortSignal) => list<Goal>(goalsPath(session), signal),
  ownerGoalSnapshot: (signal?: AbortSignal) => request<OwnerGoalSnapshot>("/goals/snapshot", { signal, cache: "no-store" }),
  goalSnapshot: (session: string, signal?: AbortSignal) =>
    request<GoalSnapshot>(goalsPath(session) + "/snapshot", { signal, cache: "no-store" }),
  createGoal: (session: string, input: { id: string; body: string } & GoalMetadata) => request<Goal>(goalsPath(session), json("POST", input)),
  updateGoal: (session: string, goal: string, change: { revision: number; body?: string; status?: GoalStatus } & GoalMetadata) =>
    request<Goal>(goalsPath(session, goal), json("PATCH", change)),
  deleteGoal: (session: string, goal: string, revision: number) => request<void>(
    goalsPath(session, goal) + "?" + new URLSearchParams({ revision: String(revision) }), { method: "DELETE" },
  ),
  goalEntries: (session: string, goal: string, cursor?: string, signal?: AbortSignal) => {
    const query = cursor ? `?${new URLSearchParams({ cursor })}` : "";
    return request<{ entries: GoalEntry[]; nextCursor?: string }>(goalsPath(session, goal) + "/entries" + query, { signal, cache: "no-store" });
  },
  send: (id: string, input: { id: string; text: string; model?: string; goalCategory?: GoalCategory;
    feedPostId?: string; replyTo?: ReplyInput; stickerId?: string; goalReference?: GoalReferenceTarget; goalIntent?: GoalIntent; attachments?: string[]; targetWorkId?: string }) =>
    request<Work>(sessionPath(id) + "/messages", json("POST", input)),
  chooseReply: (id: string, messageID: string, input: { choiceId: string; model?: string }) =>
    request<Work>(`${sessionPath(id)}/messages/${encodeURIComponent(messageID)}/quick-replies`, json("POST", input)),
  stickers: () => request<{ stickers: Sticker[] }>("/stickers", { cache: "no-store" }),
  stickerURL: (id: string) => `${base}/stickers/${encodeURIComponent(id)}/content`,
  addSticker: (file: Blob) => request<Sticker>("/stickers", { method: "POST", headers: { "Content-Type": file.type }, body: file }),
  addPictureSticker: (input: StickerSource) => request<Sticker>("/stickers", json("POST", input)),
  changeSticker: (id: string, input: StickerChange) => request<Sticker>(`/stickers/${encodeURIComponent(id)}`, json("PATCH", input)),
  deleteSticker: (id: string) => request<void>(`/stickers/${encodeURIComponent(id)}`, { method: "DELETE" }),
  feed: (cursor?: string, signal?: AbortSignal) => request<FeedPage>(
    `/feed?${new URLSearchParams(cursor ? { cursor, limit: "24" } : { limit: "24" })}`, { signal, cache: "no-store" }),
  feedPost: (id: string, signal?: AbortSignal) => request<FeedPost>(`/feed/posts/${encodeURIComponent(id)}`, { signal, cache: "no-store" }),
  feedReaction: (id: string, reaction: FeedReaction | null, signal?: AbortSignal) =>
    request<FeedPost>(`/feed/posts/${encodeURIComponent(id)}/reaction`, { ...json("PUT", { reaction }), signal }),
  shareFeedPost: (id: string, signal?: AbortSignal) => request<FeedPost>(`/feed/posts/${encodeURIComponent(id)}/share`, { method: "POST", signal }),
  feedPreferences: (signal?: AbortSignal) => request<FeedPreferences>("/feed/preferences", { signal, cache: "no-store" }),
  updateFeedPrompt: (prompt: string, signal?: AbortSignal) => request<FeedPreferences>("/feed/preferences", { ...json("PATCH", { prompt }), signal }),
  feedSchedule: (signal?: AbortSignal) => request<FeedSchedule>("/feed/schedule", { signal, cache: "no-store" }),
  updateFeedSchedule: (schedule: Omit<FeedSchedule, "updatedAt" | "maxHourlyPulses">, signal?: AbortSignal) =>
    request<FeedSchedule>("/feed/schedule", { ...json("PUT", schedule), signal }),
  feedStatus: (signal?: AbortSignal) => request<FeedStatus>("/feed/status", { signal, cache: "no-store" }),
  /** `id` is stable for one opening of the Feed, so a retried or replayed visit counts once. */
  visitFeed: (id: string, signal?: AbortSignal) =>
    request<{ admitted: boolean; run?: FeedRun; reason?: string }>("/feed/visit", { ...json("POST", { id }), signal }),
  searchFeed: (query: string, cursor?: string, signal?: AbortSignal) => request<FeedPage>(
    `/feed/search?${new URLSearchParams(cursor ? { q: query, cursor, limit: "24" } : { q: query, limit: "24" })}`, { signal, cache: "no-store" }),
  updateFeedPost: (postID: string, change: { id: string; expectedRevision: number; title?: string; body?: string }, signal?: AbortSignal) =>
    request<FeedPost>(`/feed/posts/${encodeURIComponent(postID)}`, { ...json("PATCH", change), signal }),
  reorderFeed: (change: { id: string; expectedRevision: number; postIds: string[] }, signal?: AbortSignal) =>
    request<{ revision: number }>("/feed/order", { ...json("PUT", change), signal }),
  createFeedWireBatch: (id: string, locale: string, signal: AbortSignal) => request<FeedWireBatch>("/feed/wire/batches", {
    ...json("POST", { id }), headers: { "Content-Type": "application/json", "Accept": "application/json", "Accept-Language": locale },
    signal, cache: "no-store",
  }),
  feedWireStream: (id: string, afterSeq: number, locale: string, signal: AbortSignal) => fetchAPI(
    `/feed/wire/batches/${encodeURIComponent(id)}/stream?${new URLSearchParams({ afterSeq: String(afterSeq) })}`,
    { headers: { "Accept": "application/x-ndjson", "Accept-Language": locale }, signal, cache: "no-store" }),
  regenerateFeed: (id: string, signal?: AbortSignal) =>
    request<FeedRun | { run?: FeedRun }>("/feed/regenerate", { ...json("POST", { id }), signal }),
  deleteFeedPost: (id: string, signal?: AbortSignal) =>
    request<void>(`/feed/posts/${encodeURIComponent(id)}`, { method: "DELETE", signal }),
  markFeedPostSeen: (id: string, signal?: AbortSignal) =>
    request<void>(`/feed/posts/${encodeURIComponent(id)}/seen`, { method: "POST", signal }),
  feedRuns: (signal?: AbortSignal) => list<FeedRun>("/feed/runs", signal),
  createFeedRun: (input: { id: string; sessionId: string; instruction: string; model?: string; sourceUrl?: string }, signal?: AbortSignal) =>
    request<FeedRun>("/feed/runs", { ...json("POST", input), signal }),
  ideas: (signal?: AbortSignal) => list<IdeaSummary>("/ideas", signal),
  idea: (id: string, signal?: AbortSignal) => request<IdeaDetail>(`/ideas/${encodeURIComponent(id)}`, { signal }),
  executeIdea: (id: string, input: IdeaSelection & { sessionId: string; requestId: string }) =>
    request<IdeaExecution>(`/ideas/${encodeURIComponent(id)}/execute`, json("POST", input)),
  /** Hides a suggestion card for good; files, apps and executions it produced stay. */
  dismissIdea: (id: string) => request<{ ok: boolean }>(`/ideas/${encodeURIComponent(id)}/decision`, json("POST", { decision: "dismissed" })),
  ideaFeedback: (id: string, feedback: "feedback_up" | "feedback_down", reason?: string) =>
    request<{ ok: boolean }>(`/ideas/${encodeURIComponent(id)}/feedback`, json("POST", { feedbackKind: feedback, ...(reason ? { reason } : {}) })),
  appPublication: (id: string, signal?: AbortSignal) => request<AppPublication>(publicationPath(id), { signal, cache: "no-store" }),
  appPreview: async (id: string, dark: boolean, signal: AbortSignal, etag?: string, phone = false) => {
    const response = await fetchAPI(`/apps/${encodeURIComponent(id)}/_preview/thumbnail?theme=${dark ? "dark" : "light"}${phone ? "&layout=phone" : ""}`, {
      signal, cache: "no-cache", redirect: "error",
      headers: { Accept: "image/png", ...(etag ? { "If-None-Match": etag } : {}) },
    }, Boolean(etag));
    if (response.status === 304) return null;
    if (response.headers.get("Content-Type") !== "image/png") throw new Error("Invalid app preview");
    const blob = await response.blob();
    if (!blob.size || blob.size > 2 * 1024 * 1024) throw new Error("Invalid app preview size");
    return { blob, etag: response.headers.get("ETag") ?? undefined };
  },
  appIcon: async (url: string) => {
    if (!url.startsWith(base + "/apps/")) throw new Error("Invalid app icon URL");
    const response = await fetchAPI(url.slice(base.length), { cache: "no-cache", redirect: "error", headers: { Accept: "image/png" } });
    if (response.headers.get("Content-Type") !== "image/png") throw new Error("Invalid app icon");
    const blob = await response.blob();
    if (!blob.size || blob.size > 512 * 1024) throw new Error("Invalid app icon size");
    return { blob, etag: response.headers.get("ETag")?.replace(/^"|"$/g, "") ?? "" };
  },
  appPublicationURL: (id: string, version: string) => base + embeddedPublicationPath(id, version),
  checkAppPublication: async (id: string, version: string, signal: AbortSignal) => {
    const response = await fetchAPI(embeddedPublicationPath(id, version), { method: "HEAD", redirect: "error", signal, cache: "no-store" });
    const mediaType = response.headers.get("Content-Type")?.split(";", 1)[0].trim();
    const policy = response.headers.get("Content-Security-Policy")?.split(";").map((directive) => directive.trim()) ?? [];
    if (mediaType !== "text/html" || !policy.includes("frame-ancestors 'self'") || !policy.includes("default-src 'none'") ||
        !policy.includes("connect-src 'none'") || !policy.includes("form-action 'none'")) throw new Error("Invalid embedded publication response");
  },
  tasks: (id: string, signal?: AbortSignal) => list<Task>("/tasks" + sessionQuery(id), signal),
  taskDirectory: (signal?: AbortSignal) => request<ScheduledTaskDirectory>("/tasks/directory", { signal, cache: "no-store" }),
  task: (sessionID: string, id: string, signal?: AbortSignal) => request<Task>(taskPath(id) + sessionQuery(sessionID), { signal, cache: "no-store" }),
  taskRuns: (sessionID: string, id: string, cursor?: string, signal?: AbortSignal) => {
    const query = new URLSearchParams({ sessionId: sessionID, limit: "20" });
    if (cursor) query.set("cursor", cursor);
    return request<{ runs: TaskRun[]; nextCursor?: string }>(`${taskPath(id)}/runs?${query}`, { signal, cache: "no-store" });
  },
  changeTaskPause: (sessionID: string, id: string, paused: boolean, signal?: AbortSignal) =>
    request<Task>(`${taskPath(id)}/${paused ? "pause" : "resume"}${sessionQuery(sessionID)}`, { method: "POST", signal }),
  /** Starts one run now; the same key never starts a second one. A paused task runs and stays paused. */
  runTask: (sessionID: string, id: string, key: string) =>
    request<{ queued: boolean }>(`${taskPath(id)}/run${sessionQuery(sessionID)}`, json("POST", { key })),
  createTask: (input: TaskInput) => request<Task>("/tasks", json("POST", input)),
  cancelTask: (sessionID: string, taskID: string) =>
    request<void>(`/tasks/${encodeURIComponent(taskID)}/cancel` + sessionQuery(sessionID), json("POST")),
  deleteTask: (sessionID: string, id: string) =>
    request<void>(taskPath(id) + sessionQuery(sessionID), { method: "DELETE" }),
  watchers: (signal?: AbortSignal) => request<{ revision: number; watchers: Watcher[] }>("/watchers", { signal, cache: "no-store" }),
  watcher: (id: string, signal?: AbortSignal) => request<WatcherDetail>(`/watchers/${encodeURIComponent(id)}`, { signal, cache: "no-store" }),
  enableWatcher: (id: string, isEnabled: boolean) => request<Watcher>(`/watchers/${encodeURIComponent(id)}`, json("PATCH", { isEnabled })),
  deleteWatcher: (id: string) => request<void>(`/watchers/${encodeURIComponent(id)}`, { method: "DELETE" }),
  settings: (id: string, signal?: AbortSignal) => request<FollowupSettings>("/followup" + sessionQuery(id), { signal, cache: "no-store" }),
  saveSettings: (id: string, input: FollowupSettings, signal?: AbortSignal) =>
    request<FollowupSettings>("/followup" + sessionQuery(id), { ...json("PUT", input), signal }),
  sendEvent: (id: string, text: string, signal?: AbortSignal) =>
    request<unknown>("/events", { ...json("POST", { id: newRequestID(), sessionId: id, text }), signal }),
  skills: (signal?: AbortSignal) => request<Skill[]>("/skills", { signal, cache: "no-store" }),
  setSkillEnablement: (id: string, enabled: boolean, revision: number) =>
    request<Skill>(`/skills/${encodeURIComponent(id)}/enablement`, json("PATCH", { enabled, revision })),
  setSkillGrant: (id: string, capabilityID: string, granted: boolean, version: string, revision: number) =>
    request<Skill>(`/skills/${encodeURIComponent(id)}/grants/${encodeURIComponent(capabilityID)}`,
      json("PUT", { granted, version, revision })),
  connectors: (signal?: AbortSignal) => request<Connector[]>("/connectors", { signal, cache: "no-store" }),
  channels: (signal?: AbortSignal) => request<MessageChannel[]>("/channels", { signal, cache: "no-store" }),
  channel: (id: string, signal?: AbortSignal) =>
    request<MessageChannel>(`/channels/${encodeURIComponent(id)}`, { signal, cache: "no-store" }),
  connector: (id: string, signal?: AbortSignal) => request<Connector>(connectorPath(id), { signal, cache: "no-store" }),
  connectorConnectInfo: (id: string, signal?: AbortSignal) =>
    request<ConnectorConnectInfo>(`${connectorPath(id)}/connect/info`, { signal, cache: "no-store", redirect: "error" }),
  /** Installs the program the connector runs. It goes on in the background; read the connector for its state. */
  installConnector: (id: string) => request<Connector>(connectorPath(id) + "/install", { ...json("POST", {}), cache: "no-store", redirect: "error" }),
  connectorReconnect: (id: string, accountId: string | undefined, signal?: AbortSignal) => {
    const path = accountId === undefined ? connectorPath(id) : `${connectorPath(id)}/accounts/${encodeURIComponent(accountId)}`;
    return request<ConnectorConnectInfo>(`${path}/reconnect`, {
      ...json("POST", {}), signal, cache: "no-store", redirect: "error",
    });
  },
  connectorAddAccount: (id: string, signal?: AbortSignal) =>
    request<ConnectorConnectInfo>(`${connectorPath(id)}/accounts/link`, {
      ...json("POST", {}), signal, cache: "no-store", redirect: "error",
    }),
  connectorCredential: (id: string, input: { variant?: string; fields: Record<string, string> }) =>
    request<Connector>(connectorPath(id) + "/credential", {
      ...json("PUT", input), mode: "same-origin", cache: "no-store", redirect: "error",
    }),
  connectorSignIn: (id: string, signal: AbortSignal) =>
    request<ConnectorSignIn>(connectorPath(id) + "/sign-in", {
      ...json("POST", {}), signal, mode: "same-origin", cache: "no-store", redirect: "error",
    }),
  connectorSignInStatus: (id: string, key: string, signal: AbortSignal) =>
    request<{ state: SignInState }>(connectorPath(id) + "/sign-in/" + encodeURIComponent(key), {
      signal, mode: "same-origin", cache: "no-store", redirect: "error",
    }),
  cancelConnectorSignIn: (id: string, key: string) =>
    request<{ state: SignInState }>(connectorPath(id) + "/sign-in/" + encodeURIComponent(key), {
      method: "DELETE", mode: "same-origin", cache: "no-store", redirect: "error",
    }),
  connectorDisconnect: (id: string) =>
    request<{ ok: boolean; id: string; disconnected: boolean }>(`${connectorPath(id)}/disconnect`, {
      ...json("POST", {}), cache: "no-store", redirect: "error",
    }),
  connectorUnlink: (id: string, accountId: string) =>
    request<{ unlinked: boolean }>(`${connectorPath(id)}/accounts/${encodeURIComponent(accountId)}/unlink`, {
      ...json("POST", {}), cache: "no-store", redirect: "error",
    }),
  connectorScopeLink: (id: string, method: string, accountId: string | undefined, signal?: AbortSignal) =>
    request<ConnectorConnectInfo>(`${connectorPath(id)}/scopes/${encodeURIComponent(method)}/link`, {
      ...json("POST", { accountId }), signal, cache: "no-store", redirect: "error",
    }),
  connectorAccounts: (id: string, signal?: AbortSignal) =>
    request<ConnectorAccount[]>(`${connectorPath(id)}/accounts`, { signal, cache: "no-store" }),
  connectorMethodPermissions: (id: string, signal?: AbortSignal) =>
    request<ConnectorMethodPermissions>(`${connectorPath(id)}/permissions`, { signal, cache: "no-store", redirect: "error" }),
  updateConnectorMethodPermission: (id: string, methodId: string, mode: ConnectorMethodPermissionMode, revision: string) =>
    request<ConnectorMethodPermissions>(`${connectorPath(id)}/permissions`, {
      ...json("PATCH", { methodId, mode, revision }), cache: "no-store", redirect: "error",
    }),
  resetConnectorMethodPermissions: (id: string, revision: string) =>
    request<ConnectorMethodPermissions>(`${connectorPath(id)}/permissions`, {
      ...json("DELETE", { revision }), cache: "no-store", redirect: "error",
    }),
  connectorScopeStatus: (id: string, method: string, accountID?: string, signal?: AbortSignal) => {
    const query = accountID === undefined ? "" : `?${new URLSearchParams({ accountId: accountID })}`;
    return request<ConnectorScopeStatus>(`${connectorPath(id)}/scopes/${encodeURIComponent(method)}/status${query}`, { signal, cache: "no-store" });
  },
};
