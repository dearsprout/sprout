import type * as Server from "./generated/api.ts";

/**
 * What the service sends comes from `generated/api.ts` (`go run ./scripts/generate-api`). Here a field is only made
 * narrower where the service promises more than its Go type says, such as the values of a string. Naming a field the
 * service does not have, or a type it cannot send, fails the type check.
 */
type From<Sent, Narrower extends { [Key in keyof Narrower]: Key extends keyof Sent ? Sent[Key] : never }> =
  Omit<Sent, keyof Narrower> & Narrower;

export type { HTTPSStatus, MailboxApproval, MailboxBind, MailboxDecision, MailboxMessage, MailboxPage, MailboxPatch, MailboxProvider, MailboxSignup, MailboxState, MailboxThread, Skin, SkinPaint, SkinView as SkinDirectory, Sticker, StickerChange, StickerSource, UpdateStatus } from "./generated/api.ts";

export type SessionKind = "chat" | "app" | "side_chat";

/** An app's current icon (`GET /api/v1/apps/{id}/_icon`); the ETag changes with the icon. */
export interface AppIconRef { url: string; etag: string }

export type Session = From<Server.Session, {
  /** Apps only: the current icon, or null when the app has none. */
  icon: AppIconRef | null;
  kind: SessionKind;
  mode?: "fresh" | "fork";
  /** The last visible user or assistant message (a ≤200-character summary); null when there is none. */
  lastMessage: { text: string; fromUser: boolean; createdAt: string } | null;
}>;

export type SessionChange = { title: string } | { pinned: boolean } | { archived: boolean };

export type SessionCreation = { id?: string; title?: string } & (
  | { kind: "app" }
  | { kind: "side_chat"; mode?: "fresh" }
  | { kind: "side_chat"; mode: "fork"; sourceSessionId: string; sourceMessageId?: string }
);

export type AssistantStatus = From<Server.ActivityAssistantStatus, {
  status: "online" | "responding" | "working" | "awaiting_approval";
}>;

export type BrowserStatus = "starting" | "ready" | "running" | "waiting_for_user" | "closed" | "failed" | "interrupted";

export type BrowserStreamMode = "observe" | "control";

export type BrowserStreamKey = "Backspace" | "Delete" | "Enter" | "Tab" | "Escape" | "ArrowLeft" | "ArrowRight" | "ArrowUp" | "ArrowDown" | "Home" | "End" | "PageUp" | "PageDown";

export type BrowserStreamInput =
  | { kind: "pointer_click"; x: number; y: number }
  | { kind: "pointer_drag"; x: number; y: number; toX: number; toY: number }
  | { kind: "scroll"; x: number; y: number; deltaX: number; deltaY: number }
  | { kind: "insert_text"; text: string }
  | { kind: "key"; key: BrowserStreamKey }
  | { kind: "clipboard_copy" }
  | { kind: "clipboard_paste"; text: string };

export type BrowserFrameInput = { frameId: string; x: number; y: number } & (
  | { kind: "pointer_click" }
  | { kind: "scroll"; deltaX: number; deltaY: number }
);

export type BrowserActionInput =
  | { kind: "takeover" | "return" | "close" | "observe" | "back" | "forward" | "reload" | "stop_task" }
  | { kind: "navigate"; url: string }
  | { kind: "click"; ref: string }
  | { kind: "type"; ref: string; text: string }
  | BrowserFrameInput;

export type BrowserAction = { revision: number } & BrowserActionInput;

export type BrowserRun = From<Server.BrowserSnapshot, {
  status: BrowserStatus;
  controller: "assistant" | "user" | "none";
  allowedActions: (BrowserAction["kind"] | BrowserStreamInput["kind"] | "preview")[];
  runtime?: "cloud" | "device";
  provider?: "host_chromium" | "ios_webview";
  streamModes?: BrowserStreamMode[];
  availability?: "online" | "offline";
  deviceLease?: "awaiting_user" | "active" | "expired";
}>;

export type BrowserRunList = From<Server.BrowserList, {
  runs: BrowserRun[];
}>;

/** The windows of every chat, open ones first. A window's id is unique only in its chat. */
export type BrowserRecords = From<Server.BrowserHistory, {
  runs: From<Server.BrowserRecord, { status: BrowserStatus }>[];
}>;

/** One frame of the assistant panel's stream: an activity's increment, or the name of what changed in a chat. */
export type PanelEvent = From<Server.ActivityUpdate, {
  kind: "activity.updated" | "approval.updated" | "browser.updated" | "session.renamed" | "session.archive_changed" | "session.deleted" | "mailbox.updated" | "mailbox.thread_updated";
}>;

export type BrowserPage = From<Server.BrowserPage, {
  elements: { ref: string; role: string; name: string }[];
}>;

export type MessageReaction = From<Server.MessageReaction, {
  actor: "user" | "assistant";
}>;

export type VoiceTranscriptStatus = "streaming" | "completed" | "interrupted";

export type VoiceMessageMetadata = From<Server.VoiceMessage, {
  status: VoiceTranscriptStatus | (string & {});
}>;

export type Message = From<Server.Message, {
  reactions?: MessageReaction[];
  voice?: VoiceMessageMetadata;
  attachments?: Artifact[];
  replyTo?: ReplyTo;
  cards?: MessageCard[];
  quickReplies?: {
    options: { id: string; text: string }[];
    selectedId?: string;
  };
}>;

/** One hit from `GET /messages/search`, matching the iOS `SproutMessageSearchHit`. */
export type MessageSearchHit = From<Server.MessageSearchHit, {
  sessionKind: SessionKind;
}>;

export type WidgetState = From<Server.WidgetState, {
  state: Record<string, Server.JSONValue>;
}>;

export type ChatWidget = From<Server.Widget, {
  kind: "html";
}>;

/** A spot on a picture, as shares of its width and height from the top left corner. */
export type ImagePoint = { x: number; y: number };

/** The message an answer quotes. `artifactId` is one picture or video of it, with the numbered spots or moments (in
 * seconds) that were commented on; `widgetId` and `stickerId` are one card or sticker of it. */
export type ReplyTo = Server.ReplyTo;

/** The quoted message as a new answer names it; the service adds its title and summary. */
export type ReplyInput = Omit<ReplyTo, "title" | "summary">;

/** An object shown with a message; each kind has its own fields. */
export type MessageCard = Server.Card;

export type CardOf<Kind extends MessageCard["kind"]> = Extract<MessageCard, { kind: Kind }>;

/** What stands above a user's bubble: the message it answers, or a card. */
export type MessageQuote = MessageCard | { kind: "message"; id: string } & Omit<ReplyTo, "messageId">;

/** Server-owned first-run state of the primary chat (`GET /api/v1/onboarding`). */
export type Onboarding = From<Server.Onboarding, {
  phase: "not_started" | "setup" | "welcome_pending" | "awaiting_name" | "completed" | "existing" | (string & {});
}>;

export type Work = Server.Work;

export type Task = From<Server.Task, {
  /** The full instruction the run executes. Lists and prompts use `title`. */
  text: string;
  mode?: "reminder" | "followup";
}>;

export type TaskRun = Server.TaskRun;

export type ScheduledTaskDirectory = From<Server.GetTasksDirectoryResponse, {
  tasks: Task[];
}>;

export type Watcher = From<Server.Watcher, {
  trigger: "script" | "event";
}>;

export type WatcherDetail = Watcher & Pick<Server.GetWatchersIdResponse, "runs">;

export type WatcherRun = Server.WatcherRun;

export type FollowupSettings = Server.FollowupSettings;

export interface FileEntry {
  path: string;
  size: number;
  modifiedAt?: string;
}

export type Artifact = From<Server.Attachment, {
  status: "ready" | "deleted";
  /** One of the pictures the assistant offers to pick from, counted from 1 as shown. */
  choice?: { number: number; title: string };
  /** Length and upright size of a video, when the service could read them. */
  durationMs?: number;
}> & {
  /** The local picture of an attachment whose message is still being sent. Never set by the service. */
  localPreview?: string;
};

/** What a message may carry (docs/tech/api/http-sse.md, 附件预上传暂存). */
export type UploadCapabilities = From<Server.GetUploadsCapabilitiesResponse, {
  kinds: { image: UploadKind; video: UploadKind; file: UploadKind };
}>;

export type UploadKind = From<Server.Kind, {
  mediaTypes: string[];
}>;

export type ImageCapability = From<Server.ImageCapability, {
  mediaTypes: string[];
}>;

export type VideoCapability = From<Server.VideoCapability, {
  mediaTypes: string[];
}>;

export type ArtifactPDFCapability = From<Server.PdfCapability, {
  mediaTypes: string[];
}>;

export interface VideoImportInput {
  requestId: string;
  file: File;
  thumbnail?: File;
  attachToChat: boolean;
  caption: string;
}

export type FeedReaction = "like" | "love" | "dislike";

export type FeedPost = From<Server.FeedPost, {
  origin: "intro" | "generated";
  reaction: FeedReaction | null;
  /** Expected by `PATCH /feed/posts/{id}`. */
  postRevision: number;
}>;

export type FeedPage = { posts: FeedPost[]; revision: number; orderRevision?: number; nextCursor?: string };

export type FeedRun = From<Server.FeedRun, {
  state: "queued" | "running" | "ready" | "empty" | "failed" | "cancelled";
  trigger: "manual" | "scheduled" | "brief_changed" | "visit";
}>;

export interface FeedPreferences { prompt: string; updatedAt: string; revision: number }

export type FeedSchedule = From<Server.GetFeedScheduleResponse, {
  policy?: "system" | "activity" | (string & {});
}>;

export type FeedStatus = From<Server.FeedStatus, {
  activeRun?: FeedRun;
  latestRun?: FeedRun;
}>;

/** A Wire v2 batch handle. `status` and `reason` are open sets; unknown values are read as progress. */
export interface FeedWireBatch { id: string; status?: string; reason?: string; units?: number }

export type FeedEvent = From<Server.FeedEvent, {
  post?: FeedPost;
  lane?: "edition" | "pulse" | "wire" | "bureau";
  kind: "post_published" | "run_changed" | "reaction_changed" | "discussion_recorded" | "preferences_changed" | "schedule_changed" | "share_recorded"
    | "post_deleted" | (string & {});
}>;

export interface IdeaSummary { expiresAt?: string; id: string; icon: string; title: string; summary: string; category: string; kind: SessionKind }

export type IdeaDetail = From<Server.IdeaDetail, {
  preview: { title: string; description: string };
  items: { id: string; title: string; summary: string; selectable: boolean }[];
}>;

export type IdeaSelection = { mode: "full" } | { mode: "selectedItems"; itemIds: string[] };

export type IdeaExecution = From<Server.IdeaExecution, {
  status: "building" | "needs_user_input" | "failed" | "completed";
  app: Session;
}>;

export type AppPublication = From<Server.GetAppsIdPublicationResponse, {
  kind: "static_page";
  resources: { name: string; mediaType: string; sha256: string; size: number }[];
}>;

export type GoalStatus = "active" | "paused" | "completed" | "archived";

export type GoalCategory = "career" | "health" | "interests" | "money" | "productivity" | "relationships" | "something_else";

export interface GoalMetadata {
  title?: string;
  summary?: string;
  category?: GoalCategory;
}

export type Goal = From<Server.Goal, {
  status: GoalStatus;
  source: "user_goal" | "assistant_tracking";
  attentionKind: "user_action_required" | "new_information" | "does_not_need_attention";
}>;

export type GoalSnapshot = From<Server.GoalSnapshot, {
  goals: Goal[];
  tracking: Goal[];
}>;

export type OwnedGoal = From<Server.OwnedGoal, {
  status: GoalStatus;
  source: Goal["source"];
  attentionKind: Goal["attentionKind"];
}>;

export type OwnerGoalSnapshot = From<Server.GoalOwnerSnapshot, {
  goals: OwnedGoal[];
  tracking: OwnedGoal[];
}>;

export type GoalUpdate = Server.GoalOwnerEvent;

export type GoalIntent = "add_subgoal";

export type GoalReferenceTarget = Server.GoalReference;

export type GoalEntry = From<Server.GoalEntry, {
  kind?: "created" | "progress";
}>;

export interface IdentityFields {
  name: string;
  character?: string;
  vibe?: string;
  emoji?: string;
  tagline?: string;
  description?: string;
}

export type AvatarVariant = Server.WorkingAvatarView;

export type AvatarMotionState = "idle" | "working" | "waking" | "making_something" | "milestone_level_up";

/** One finished animation of a drawn avatar, with its first picture. */
export interface AvatarClip { state: AvatarMotionState; video: string; still: string }

/** Keyed by `AvatarMotionState`; a state without a video is absent. */
export type AvatarVideoSet = Record<string, string>;

export type Avatar = From<Server.AvatarView, {
  /** `sprout` is the built-in factory avatar. */
  activeStem?: string;
  /** Status videos by state; a missing state means this avatar has no such video. */
  videoVariants?: AvatarVideoSet;
  darkmodeVideoVariants?: AvatarVideoSet;
  /** Light first frame per state; the dark frame is the same URL with `appearance=dark`. */
  videoStartFrames?: AvatarVideoSet;
}>;

export type Identity = IdentityFields & { avatar: Avatar };

export type PersonaDocumentID = "identity" | "soul" | "memory";

export type PersonaDocument = From<Server.PersonaDocumentView, {
  id: PersonaDocumentID;
}>;

export type VoiceOption = From<Server.Voice, {
  preview?: { url: string; mediaType: "audio/mpeg" };
}>;

export type VoiceCurrent = From<Server.VoiceSelection, {
  source: "stored" | "default" | "none";
  status: "available" | "empty" | "unknown" | "unavailable";
}>;

export type VoiceCatalog = From<Server.VoiceCatalog, {
  status: "available" | "empty" | "unknown";
  reason?: "not_configured" | "catalog_unreadable";
  voices: VoiceOption[];
  current: VoiceCurrent;
}>;

export type VoiceCapabilities = Server.VoiceCapabilities;

/** Dictation (docs/tech/voice.md): 16 kHz mono PCM16LE, uploaded whole or streamed over sprout.asr.v1. */
export type SpeechCapabilities = Server.GetSpeechCapabilitiesResponse;

export type VoiceCall = From<Server.VoiceCall, {
  status: "waiting_for_media" | "connecting" | "active" | "ended" | "failed";
  mode: "vad" | "manual";
  /** Whether the call accepts conversation.item.truncate; Bailian Omni calls do not. */
  supportsTruncate?: boolean;
}>;

export type IncomingCall = From<Server.VoiceIncoming, {
  status: "ringing" | "answered" | "declined" | "missed" | "cancelled" | "failed";
}>;

export type Skill = From<Server.SkillView, {
  reason?: SkillUnavailableReason;
  scope?: "instance";
  requiredCapabilities?: SkillCapability[];
  // Read-only metadata. `id` is relative to the package directory.
  sources?: SkillSource[];
}> & {
  path?: string;
};

export type SkillUnavailableReason =
  | "disabled"
  | "missing_grants"
  | "load_failed"
  | "source_conflict"
  | "unsupported_requirement"
  | "unsupported_descriptor"
  | "host_unverified"
  | "unsupported_amends"
  | (string & {});

export type SkillSource = From<Server.SkillSource, {
  type: "builtin" | "skills_dir";
}>;

export type SkillCapability = From<Server.SkillGrant, {
  status: "granted" | "missing";
  scope: "instance";
}>;

export type ConnectorMethod = From<Server.ConnectorMethod, {
  requiredScopes: string[];
}>;

export interface ConnectorForm {
  steps: string[];
  helpUrl?: string;
  helpLabel?: string;
  fields?: { id: string; label: string; placeholder: string; kind: "secret" | "text" | "email" | "multiline" }[];
}

export interface ConnectorSignIn { id: string; url: string; code?: string; expiresAt: string }

export type SignInState = "pending" | "scanned" | "connected" | "expired";

export type Connector = From<Server.ConnectorEntry, {
  connection: { type: "oauth" }
    | { type: "device"; capability: "calendar" | "reminders" | "maps" }
    | (ConnectorForm & { type: "credential"; note?: string; variants?: (ConnectorForm & { id: string; label: string })[] })
    | { type: "sign_in"; signInType?: "device_code" | "url"; label: string; steps: string[] };
  managementKind: "auth" | "policy_only";
  methods: ConnectorMethod[];
  state: "connected" | "disconnected" | "coming_soon";
  /** A known code, or the reason written out for connectors that run a program. */
  unavailableReason?:
    | (string & {})
    | "unavailable"
    | "coming_soon";
  allowedActions: string[];
  /** The program the connector runs, while it is not installed. */
  installation?: { name: string; state: "missing" | "installing" | "failed"; error?: string };
  category?: { id: string; title: string };
  /** Same-origin brand icon (transparent square SVG or PNG); `darkUrl` is for the dark theme. */
  icon?: { url: string; darkUrl?: string };
}>;

export type ConnectorAccount = Server.ConnectorAccount;

export type ConnectorConnectInfo = Server.ConnectorConnectInfo;

export type ConnectorScopeStatus = From<Server.ConnectorAccess, {
  status: "granted" | "missing" | "unknown";
  requiredScopes: string[];
  grantedScopes?: string[];
}>;

export type ConnectorMethodPermissionMode = "allow" | "ask" | "deny";

export type ConnectorMethodPermission = From<Server.ConnectorMethodPermission, {
  mode: ConnectorMethodPermissionMode;
  modeOptions: ConnectorMethodPermissionMode[];
  modeSource?: "default" | "user_override";
}>;

export type ConnectorMethodPermissions = From<Server.ConnectorMethodPermissionSnapshot, {
  sections: {
    label?: string;
    groups: { label?: string; methods: ConnectorMethodPermission[] }[];
  }[];
}>;

export type SproutEvent = Server.ChatEvent;

export type PermissionCategory = "connectors" | "websites" | "apps" | "tasks" | "network" | "exec";

export type ConnectorPolicy = "ask_sensitive" | "ask_always";

export type WebsitePolicy = "ask_unfamiliar_or_sharing" | "ask_always";

export type ApprovalLevel = "ask" | "auto" | "full";

export type SiteRule = "default" | "ask" | "allow" | "deny";

export type PublicSearchRule = Exclude<SiteRule, "ask">;

export type PublicSearchScope =
  | { category: "apps"; id: string }
  | { category: "tasks"; appId: string; id: string };

export type PermissionGroup = From<Server.Group, {
  category: PermissionCategory;
}>;

export type PermissionSnapshot = From<Server.Snapshot, {
  defaults: { level: ApprovalLevel; connectors: ConnectorPolicy; websites: WebsitePolicy };
  groups: PermissionGroup[];
}>;

export interface PermissionInventory extends PermissionGroup {
  revision: number;
  entries: { id: string; title: string; mode?: SiteRule; familiar?: boolean; publicSearch?: true; appId?: string }[];
}

/** Every answer the service may offer; an unknown future value is carried as a string and not shown. */
export type ApprovalDecision = "allow_once" | "allow_for_this_task" | "allow_all_web_access_for_this_task" | "allow_always" | "deny"
  | (string & {});

/** Browser access granted for one running task: one site (`task_site`) or all browsing (`task_web`, origin "*"). */
export type BrowserGrant = From<Server.BrowserGrant, {
  scope: "task_site" | "task_web" | (string & {});
}>;

export type BrowserGrants = From<Server.BrowserGrantList, {
  grants: BrowserGrant[];
}>;

export type ApprovalStatus = "pending" | "approved" | "denied" | "expired" | "consumed" | "revoked";

export type Approval = From<Server.Approval, {
  category: PermissionCategory | "instance";
  /** What the request does and why, in the service's words; absent until they are written. */
  title?: string;
  status: ApprovalStatus;
  decision?: ApprovalDecision;
  allowedDecisions: ApprovalDecision[];
}>;

export type ApprovalList = From<Server.ApprovalList, {
  pending: Approval[];
  recent: Approval[];
}>;

export type TaskInput = Omit<Task, "id" | "state" | "runState" | "dueAt" | "title" | "summary" | "archivedAt"> & { id?: string; dueAt?: string };

/** The roles a runtime carries out; the others call a provider directly. */
export type TextModelRole = "main" | "background" | "feed" | "organize" | "summary" | "browser";

/** Roles with a page of their own. */
export type PagedModelRole = AssignedModelRole | "speech";

/** Dictation on the service's own computer. */
export type LocalSpeech = From<Server.ModelLocalSpeech, {
  state: "not_downloaded" | "downloading" | "verifying" | "preparing" | "ready" | "failed" | "unsupported";
}>;

/** Roles with a choice between providers and runtimes. */
export type AssignedModelRole = TextModelRole | "image";

export type ServiceModelRole = TextModelRole | "speech" | "call" | "synthesis" | "image" | "video";

export type ServiceModel = From<Server.ModelRoleStatus, {
  id: ServiceModelRole;
}>;

export type ModelProvider = From<Server.ModelProvider, {
  roles: ServiceModelRole[];
  models: { id: string }[];
}>;

export type ServiceModelSettings = From<Server.ModelSnapshot, {
  status: "applied";
  roles: ServiceModel[];
  providers: ModelProvider[];
  /** Absent from services that predate account management. */
  accounts?: ModelAccount[];
  vendors?: ModelVendor[];
  assignments: ModelAssignment[];
  localSpeech?: LocalSpeech;
  /** Only in answers that asked for them. */
  runtimes?: ModelRuntime[];
}>;

/** An absent runtime follows the parent role; `builtin` is Sprout itself. */
export type ModelSelection = Server.ModelSelection;
export type ModelAssignment = From<Server.ModelAssignment, { id: AssignedModelRole; parent?: TextModelRole }>;
/** `thinking` is null until asked for that model, and empty when it cannot be adjusted. */
export type RuntimeModel = Server.ModelRuntimeModel;
export type ModelRuntime = Server.ModelRuntime;

/** Connections of one vendor that share a key. Keys are written, never returned. */
export type ModelAccount = From<Server.ModelAccount, {
  providerIds: string[];
  roles: ServiceModelRole[];
}>;

/** `roles`: what adding it can serve. */
export type ModelVendor = { id: string; name: string; keyHint?: string; custom: boolean; roles: ServiceModelRole[] };

export type ModelAccountDraft = {
  revision: number; vendorId: string; apiKey: string;
  name?: string; baseUrl?: string; protocol?: "chat_completions" | "responses"; models?: string[];
};

export type ModelAccountChange = { accountId: string; verified: boolean; settings: ServiceModelSettings };

export type TokenUsage = { calls: number; failed: number; inputTokens: number; cachedInputTokens: number; outputTokens: number; reasoningTokens: number };

/** Text tokens counted by the service. `daily` runs oldest first and ends with today. */
export type ModelUsage = {
  days: number;
  timeZone: string;
  startedAt?: string;
  accounts: (TokenUsage & {
    id: string;
    models: (TokenUsage & { id: string })[];
    daily: { date: string; calls: number; inputTokens: number; outputTokens: number }[];
  })[];
};

/** Read from the vendor on request. */
export type ModelQuota = From<Server.ModelQuota, {
  status: "ok" | "unsupported" | "unauthorized" | "failed";
  windows: ModelQuotaWindow[];
}>;

export type ModelQuotaWindow = From<Server.ModelWindow, {
  state: "active" | "exhausted" | "unlimited";
}>;

/** Whether the cloud browser's cookies and site data can be cleared now. */
export type BrowserCookieStatus = { clearable: boolean; reason?: "browser_unavailable" | "browser_active" | string };

export type WebNotificationStatus = { available: boolean; reason?: string; vapidPublicKey: string; enabled: boolean };

export type WebNotificationTarget = { targetKind: "session" | "feed" | string; sessionId: string; messageId: string; feedRunId?: string };

export type MessageChannel = From<Server.ChannelEntry, {
  status: "unlinked" | "link_pending" | "linked" | "unavailable";
  connectionState?: "connected" | "reconnecting";
}>;

/** Whether the service looks for new versions, and installs them by itself while idle. */
export type UpdateMode = "off" | "notify" | "auto";
