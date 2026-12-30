import { useReducedMotion } from "@/lib/reduced-motion";
import { createContext, useContext, useEffect, useRef, useState } from "react";
import type { CSSProperties } from "react";
import type { AssistantStatus, Avatar, AvatarMotionState } from "@/client/api";
import { cn } from "@/lib/utils";
import { useBrowserDark, usePortraitBackdrop } from "@/lib/browser-theme";
import type { PortraitBackdrop } from "@/lib/browser-theme";
import { useMilestoneSequence } from "./avatar-milestone";
import { avatarMotionLoops, avatarMotionState, avatarStillURLs, avatarVideoURL } from "./avatar-motion";
import defaultAvatarDark from "./assets/default-avatar-dark.webp";
import defaultAvatarLight from "./assets/default-avatar-light.webp";

export type ChatThemeID = "avatar" | "sky" | "mono" | "sand" | "blue" | "violet" | "pink" | "orange" | "lime";

export interface ChatThemeSpec {
  readonly id: ChatThemeID;
  readonly title: string;
  readonly storedHex?: string;
  readonly light: string;
  readonly dark: string;
  readonly lightText: string;
  readonly darkText: string;
}

/** Matches iOS `ChatTheme.allCases` in `Design/Tokens.swift`. */
export const chatThemes: readonly ChatThemeSpec[] = [
  { id: "avatar", title: "跟随形象", storedHex: undefined, light: "#b9dbff", dark: "#0073e8", lightText: "#111113", darkText: "#ffffff" },
  { id: "sky", title: "天蓝", storedHex: "#cce5ff", light: "#cce5ff", dark: "#0073e8", lightText: "#111113", darkText: "#ffffff" },
  { id: "mono", title: "黑白", storedHex: "#000000", light: "#000000", dark: "#ffffff", lightText: "#ffffff", darkText: "#000000" },
  { id: "sand", title: "沙色", storedHex: "#e3dbd2", light: "#e3dbd2", dark: "#8e7056", lightText: "#111113", darkText: "#ffffff" },
  { id: "blue", title: "蓝", storedHex: "#b9dbff", light: "#b9dbff", dark: "#0073e8", lightText: "#111113", darkText: "#ffffff" },
  { id: "violet", title: "紫", storedHex: "#dcc5f2", light: "#dcc5f2", dark: "#9657d7", lightText: "#111113", darkText: "#ffffff" },
  { id: "pink", title: "粉", storedHex: "#febae0", light: "#febae0", dark: "#e40882", lightText: "#111113", darkText: "#ffffff" },
  { id: "orange", title: "橙", storedHex: "#ffd9b7", light: "#ffd9b7", dark: "#c86a00", lightText: "#111113", darkText: "#ffffff" },
  { id: "lime", title: "黄绿", storedHex: "#e1efc7", light: "#e1efc7", dark: "#638c25", lightText: "#111113", darkText: "#ffffff" },
] as const;

export function storedChatTheme(hex?: string | null): ChatThemeSpec | undefined {
  const normalized = validColor(hex ?? undefined)?.toLowerCase();
  if (!normalized) return undefined;
  return chatThemes.find((item) => item.storedHex === normalized);
}

export function themeBubbleColor(theme: ChatThemeSpec, dark: boolean) {
  return dark ? theme.dark : theme.light;
}

export interface ResolvedBubbleColors {
  background: string;
  foreground: string;
  /** A skin's gradient or picture over the plain colour, for the bubble itself. */
  surface?: (radius?: string) => CSSProperties;
}

/** Matches iOS `ChatBubbleColors.resolve(override:avatarColor:)` across light and dark modes. */
export function resolveChatBubbleColors(
  override: string | undefined,
  avatarColor: string | undefined,
  dark: boolean,
): ResolvedBubbleColors {
  const overrideTheme = storedChatTheme(override);
  if (overrideTheme) {
    return {
      background: dark ? overrideTheme.dark : overrideTheme.light,
      foreground: dark ? overrideTheme.darkText : overrideTheme.lightText,
    };
  }
  const customOverride = customBubbleColors(override, dark);
  if (customOverride) return customOverride;

  const avatarTheme = storedChatTheme(avatarColor);
  if (avatarTheme) {
    return {
      background: dark ? avatarTheme.dark : avatarTheme.light,
      foreground: dark ? avatarTheme.darkText : avatarTheme.lightText,
    };
  }
  const customAvatar = customBubbleColors(avatarColor, dark);
  if (customAvatar) return customAvatar;

  const standard = chatThemes.find((item) => item.id === "blue")!;
  return {
    background: dark ? standard.dark : standard.light,
    foreground: dark ? standard.darkText : standard.lightText,
  };
}

function customBubbleColors(hex: string | undefined, dark: boolean): ResolvedBubbleColors | undefined {
  const normalized = validColor(hex)?.toLowerCase();
  if (!normalized) return undefined;
  const r = parseInt(normalized.slice(1, 3), 16) / 255;
  const g = parseInt(normalized.slice(3, 5), 16) / 255;
  const b = parseInt(normalized.slice(5, 7), 16) / 255;
  if (!dark) {
    return {
      background: normalized,
      foreground: relativeLuminance(r, g, b) >= 0.179 ? "#121212" : "#ffffff",
    };
  }
  const { h, s } = rgbToHsv(r, g, b);
  const darkS = Math.min(1, Math.max(0.75, s * 3));
  const darkV = 0.78;
  return {
    background: hsvToHex(h, darkS, darkV),
    foreground: "#ffffff",
  };
}

function relativeLuminance(r: number, g: number, b: number) {
  const lin = (v: number) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
}

function rgbToHsv(r: number, g: number, b: number) {
  const max = Math.max(r, g, b);
  const min = Math.min(r, g, b);
  const d = max - min;
  let h = 0;
  if (d > 0) {
    if (max === r) h = ((g - b) / d + (g < b ? 6 : 0)) / 6;
    else if (max === g) h = ((b - r) / d + 2) / 6;
    else h = ((r - g) / d + 4) / 6;
  }
  const s = max === 0 ? 0 : d / max;
  return { h, s, v: max };
}

function hsvToHex(h: number, s: number, v: number) {
  const i = Math.floor(h * 6);
  const f = h * 6 - i;
  const p = v * (1 - s);
  const q = v * (1 - f * s);
  const t = v * (1 - (1 - f) * s);
  let r = 0, g = 0, b = 0;
  switch (i % 6) {
    case 0: r = v; g = t; b = p; break;
    case 1: r = q; g = v; b = p; break;
    case 2: r = p; g = v; b = t; break;
    case 3: r = p; g = q; b = v; break;
    case 4: r = t; g = p; b = v; break;
    case 5: r = v; g = p; b = q; break;
  }
  const byte = (n: number) => Math.round(Math.min(1, Math.max(0, n)) * 255).toString(16).padStart(2, "0");
  return `#${byte(r)}${byte(g)}${byte(b)}`;
}

/** The assistant's look for places far from the shell, such as the browser viewer. */
export const AssistantLook = createContext<{ avatar?: Avatar; status?: AssistantStatus }>({});

/** The assistant's own portrait, playing its current status. */
export function AssistantPortrait({ className, still }: { className?: string; still?: boolean }) {
  const { avatar, status } = useContext(AssistantLook);
  return <AvatarPortrait avatar={avatar} status={status?.status} workKind={status?.workKind} className={className} still={still} />;
}

export function AvatarPortrait({
  avatar,
  className,
  style,
  dark,
  backdrop,
  preview,
  status,
  workKind,
  still,
}: {
  avatar?: Avatar;
  className?: string;
  style?: CSSProperties;
  dark?: boolean;
  backdrop?: PortraitBackdrop;
  preview?: string;
  status?: AssistantStatus["status"];
  /** The running work kind; a App build shows the making-something video. */
  workKind?: string;
  /** Never play status videos, e.g. for small swatches. Previews of chosen images are always still. */
  still?: boolean;
}) {
  const browserDark = useBrowserDark();
  const storedBackdrop = usePortraitBackdrop();
  const reduceMotion = useReducedMotion();
  const milestone = useMilestoneSequence();
  const [playedMilestone, setPlayedMilestone] = useState(milestone);
  const resolvedBackdrop: PortraitBackdrop = backdrop ?? (dark !== undefined ? "system" : storedBackdrop);
  const pickDark = dark ?? (resolvedBackdrop === "dark" || (resolvedBackdrop === "system" && browserDark));
  const origin = typeof window === "undefined" ? "" : window.location.origin;
  const animated = !still && !preview && dark === undefined && !reduceMotion;
  const settled = useSettledMotion(avatarMotionState(status, workKind));
  const milestoneVideo = animated && milestone > playedMilestone
    ? avatarVideoURL(avatar, "milestone_level_up", pickDark, origin) : undefined;
  const state: AvatarMotionState = milestoneVideo ? "milestone_level_up" : settled;
  const video = milestoneVideo ?? (animated ? avatarVideoURL(avatar, state, pickDark, origin) : undefined);

  useEffect(() => {
    // Nothing to play: the milestone is over for this portrait. A safety timer covers a stalled video.
    if (milestone <= playedMilestone) return;
    if (!milestoneVideo) { setPlayedMilestone(milestone); return; }
    const timer = window.setTimeout(() => setPlayedMilestone(milestone), 12_000);
    return () => window.clearTimeout(timer);
  }, [milestone, milestoneVideo, playedMilestone]);

  // A light-only video keeps the light still underneath, so the plate does not change when it starts.
  const stillDark = pickDark && !(video && video === avatarVideoURL(avatar, state, false, origin));
  const choices = [preview, ...avatarStillURLs(avatar, state, stillDark, origin)].filter((source): source is string => Boolean(source));
  const plateClass = resolvedBackdrop === "light"
    ? "bg-white border border-[#e6e6e6] dark:border-[#2a2a2a]"
    : resolvedBackdrop === "dark"
      ? "bg-black border border-[#e6e6e6] dark:border-[#2a2a2a]"
      : "";
  return (
    <span aria-hidden="true" style={style} data-avatar-state={state}
      className={cn("relative inline-block shrink-0 overflow-hidden rounded-full align-top", plateClass, className)}>
      <PortraitStill choices={choices} fallback={pickDark ? defaultAvatarDark : defaultAvatarLight} />
      {video && <PortraitVideo src={video} loop={avatarMotionLoops(state)}
        onEnded={() => { if (state === "milestone_level_up") setPlayedMilestone(milestone); }} />}
    </span>
  );
}

/** A status that briefly drops to idle (a page switch re-reading the status) does not swap the artwork. */
function useSettledMotion(state: AvatarMotionState) {
  const [settled, setSettled] = useState(state);
  useEffect(() => {
    if (state === settled) return;
    if (state !== "idle") { setSettled(state); return; }
    const timer = window.setTimeout(() => setSettled(state), 900);
    return () => window.clearTimeout(timer);
  }, [state, settled]);
  return state === "idle" ? settled : state;
}

/** Images this page already decoded; a remounted portrait shows them at once instead of the default artwork. */
const decodedImages = new Set<string>();

function PortraitStill({ choices, fallback }: {
  choices: string[];
  /** Bundled default avatar, shown when the service has no image or it fails to load. */
  fallback: string;
}) {
  const [failed, setFailed] = useState<Set<string>>(() => new Set());
  const target = choices.find((source) => !failed.has(source)) ?? fallback;
  // Keep the previous artwork until the next one is decoded, so a state change never flashes.
  const [shown, setShown] = useState(() => decodedImages.has(target) ? target
    : choices.find((source) => decodedImages.has(source)) ?? fallback);
  const fail = (source: string) => setFailed((previous) => new Set(previous).add(source));

  useEffect(() => {
    if (target === shown) return;
    if (decodedImages.has(target) || target === fallback) { setShown(target); return; }
    let cancelled = false;
    const probe = new Image();
    probe.referrerPolicy = "no-referrer";
    probe.src = target;
    probe.decode().then(() => {
      decodedImages.add(target);
      if (!cancelled) setShown(target);
    }, () => {
      if (!cancelled) fail(target);
    });
    return () => { cancelled = true; };
  }, [target, shown, fallback]);

  return (
    <img
      src={shown}
      alt=""
      draggable={false}
      referrerPolicy="no-referrer"
      className="absolute inset-0 size-full object-cover"
      onLoad={() => { if (shown !== fallback) decodedImages.add(shown); }}
      onError={() => {
        if (shown === fallback) return;
        decodedImages.delete(shown);
        fail(shown);
        setShown(fallback);
      }}
    />
  );
}

/** Status videos are small; each is fetched once per page and replayed from memory. */
const videoBlobs = new Map<string, Promise<string>>();
/** When each looping video first played, so a remounted portrait (a page switch) resumes in step. */
const videoEpochs = new Map<string, number>();

function videoBlob(src: string) {
  let blob = videoBlobs.get(src);
  if (!blob) {
    blob = fetch(src, { credentials: "same-origin" }).then((response) => {
      if (!response.ok) throw new Error(`avatar video ${response.status}`);
      return response.blob();
    }).then((body) => URL.createObjectURL(body));
    blob.catch(() => { videoBlobs.delete(src); });
    videoBlobs.set(src, blob);
  }
  return blob;
}

/** A muted avatar animation over its still, for the conversation and the share sheet. */
export function LoopingAvatarVideo({ src, className }: { src: string; className?: string }) {
  const reduceMotion = useReducedMotion();
  const [playing, setPlaying] = useState<{ src: string; url: string; ready: boolean }>();
  useEffect(() => {
    if (reduceMotion) return;
    let cancelled = false;
    videoBlob(src).then((url) => { if (!cancelled) setPlaying({ src, url, ready: false }); }, () => undefined);
    return () => { cancelled = true; };
  }, [src, reduceMotion]);
  if (reduceMotion || playing?.src !== src) return null;
  return <video aria-hidden="true" src={playing.url} muted autoPlay loop playsInline disablePictureInPicture
    className={cn("pointer-events-none object-cover transition-opacity duration-150", playing.ready ? "opacity-100" : "opacity-0", className)}
    onPlaying={() => setPlaying((value) => value && { ...value, ready: true })} />;
}

interface VideoLayer { src: string; url: string; ready: boolean }

/** The playing video stays on screen until the next state's video has started, then it is removed. */
function PortraitVideo({ src, loop, onEnded }: { src: string; loop: boolean; onEnded: () => void }) {
  const [layers, setLayers] = useState<VideoLayer[]>([]);
  const ended = useRef(onEnded);
  useEffect(() => { ended.current = onEnded; });

  useEffect(() => {
    let cancelled = false;
    videoBlob(src).then((url) => {
      if (cancelled) return;
      setLayers((previous) => previous.some((layer) => layer.src === src) ? previous
        : [...previous.filter((layer) => layer.ready).slice(-1), { src, url, ready: false }]);
    }, () => undefined);
    return () => { cancelled = true; };
  }, [src]);

  return layers.map((layer) => (
    <video
      key={layer.src}
      src={layer.url}
      muted
      autoPlay
      playsInline
      disablePictureInPicture
      loop={layer.src === src && loop}
      className={cn("absolute inset-0 size-full object-cover", layer.ready ? "opacity-100" : "opacity-0")}
      onLoadedMetadata={(event) => {
        // Loops continue where the last portrait left them; the one-shot milestone always starts at the top.
        const video = event.currentTarget;
        if (!video.loop || !Number.isFinite(video.duration) || video.duration <= 0) return;
        const epoch = videoEpochs.get(layer.src);
        if (epoch === undefined) videoEpochs.set(layer.src, performance.now());
        else video.currentTime = ((performance.now() - epoch) / 1000) % video.duration;
      }}
      onPlaying={() => setLayers((previous) => {
        // The current video replaces everything once it plays; an older one that resumes changes nothing.
        if (layer.src !== src) return previous;
        return previous.filter((item) => item.src === src).map((item) => ({ ...item, ready: true }));
      })}
      onEnded={() => { if (layer.src === src) ended.current(); }}
      onError={() => setLayers((previous) => previous.filter((item) => item.src !== layer.src))}
    />
  ));
}

export function validColor(value?: string) {
  return value && /^#[0-9a-f]{6}$/i.test(value) ? value : undefined;
}

export function contrastingText(color?: string) {
  const hex = validColor(color);
  if (!hex) return undefined;
  const rgb = [1, 3, 5].map((offset) => parseInt(hex.slice(offset, offset + 2), 16) / 255);
  return relativeLuminance(rgb[0], rgb[1], rgb[2]) < 0.179 ? "text-white" : "text-[#111112]";
}
