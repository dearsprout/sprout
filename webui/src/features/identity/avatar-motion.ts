import type { AssistantStatus, Avatar, AvatarMotionState } from "../../client/api";

/**
 * Picks the avatar status video for an assistant status. iOS `AvatarMotion.state` uses the same table.
 * - online / unknown: idle
 * - awaiting_approval: waking (the assistant is waiting for you)
 * - working / responding: working; a App build reads as making_something
 * The one-shot milestone is triggered by goal completion, not by the status snapshot.
 */
export function avatarMotionState(status?: AssistantStatus["status"], workKind?: string): AvatarMotionState {
  switch (status) {
    case "awaiting_approval": return "waking";
    case "working":
    case "responding": return workKind === "app_task" ? "making_something" : "working";
    default: return "idle";
  }
}

/** Only the milestone plays once; the other states loop. */
export function avatarMotionLoops(state: AvatarMotionState) {
  return state !== "milestone_level_up";
}

/** Same-origin media URL with the avatar revision; anything else is ignored. */
export function localAvatarURL(value: string | undefined, revision: number, origin: string, pathname?: string) {
  if (!value) return undefined;
  try {
    const url = new URL(value, origin);
    if (url.origin !== origin || (url.protocol !== "http:" && url.protocol !== "https:")
      || url.username || url.password || (pathname && url.pathname !== pathname)) return undefined;
    if (!url.searchParams.has("revision")) url.searchParams.set("revision", String(revision));
    return url.href;
  } catch {
    return undefined;
  }
}

function darkAppearance(value: string | undefined) {
  if (!value) return undefined;
  try {
    const url = new URL(value);
    url.searchParams.set("appearance", "dark");
    return url.href;
  } catch {
    return undefined;
  }
}

/** Video for the state, dark artwork first when the plate is dark. Missing means the avatar has no such video. */
export function avatarVideoURL(avatar: Avatar | undefined, state: AvatarMotionState, dark: boolean, origin: string) {
  if (!avatar) return undefined;
  const revision = avatar.revision ?? 0;
  const pathname = "/api/v1/assistant/avatar/media";
  return (dark ? localAvatarURL(avatar.darkmodeVideoVariants?.[state], revision, origin, pathname) : undefined)
    ?? localAvatarURL(avatar.videoVariants?.[state], revision, origin, pathname);
}

/** Still images in preference order for the state: its start frame, the working images, then the main image. */
export function avatarStillURLs(avatar: Avatar | undefined, state: AvatarMotionState, dark: boolean, origin: string) {
  if (!avatar) return [];
  const revision = avatar.revision ?? 0;
  const closeUp = state === "idle" || state === "milestone_level_up";
  const frame = state !== "working"
    ? localAvatarURL(avatar.videoStartFrames?.[state], revision, origin, "/api/v1/assistant/avatar/media") : undefined;
  const working = state === "working" || state === "making_something" ? avatar.variants?.working : undefined;
  const workingPath = "/api/v1/assistant/avatar/working/image";
  const choices = [
    // The dark main image is the same close-up on black.
    dark ? closeUp && frame ? localAvatarURL(avatar.darkmodeImage, revision, origin) : darkAppearance(frame) : undefined,
    frame,
    working && dark ? localAvatarURL(working.darkmodeImage, working.revision, origin, workingPath) : undefined,
    working ? localAvatarURL(working.image, working.revision, origin, workingPath) : undefined,
    dark ? localAvatarURL(avatar.darkmodeImage, revision, origin) : undefined,
    localAvatarURL(avatar.image, revision, origin),
  ];
  return [...new Set(choices.filter((value): value is string => Boolean(value)))];
}
