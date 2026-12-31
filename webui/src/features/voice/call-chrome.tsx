import { Maximize2, Mic, Minimize2 } from "@/components/ui/icons";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { CSSProperties } from "react";
import type { Avatar } from "@/client/api";
import { glassSurface, headerCapsule } from "@/components/ui/glass";
import { AvatarPortrait } from "@/features/identity/portrait";
import { microphoneUnavailable } from "@/features/voice/capabilities";
import { needsHTTPS } from "@/features/voice/https-help";
import type { AnsweredCall } from "@/features/voice/incoming-call";
import { useVoiceCall } from "@/features/voice/use-voice-call";
import { useBackgroundVoice } from "@/features/voice/voice-preferences";
import { tapHaptic } from "@/lib/haptics";
import { useShowsAvatar } from "@/lib/browser-theme";
import { PhoneDownIcon, PhoneIcon } from "@/components/ui/phone-icon";
import { cn } from "@/lib/utils";
import { avatarChrome, useToast } from "@/components/ui/toast";

/**
 * The in-place voice call of the chat header, as iOS (`Workspace.startVoiceCall`, `VoiceCallMenuPill`, `AssistantHeader`): the
 * header's phone button starts the call at once — no sheet — and grows down into hang-up, mute and resize; the
 * assistant's portrait grows into a large circle, or across the top of the screen when enlarged; the transcript stays
 * in the chat. A failure, an unconfirmed end or a warning shows as a short toast and the header folds back.
 */

/** iOS `VoiceCallMetrics.compactDiameter`: about 170 pt, never below 124. */
export function compactDiameter(width: number) {
  return width > 0 ? Math.min(170, Math.max(124, width * 0.4)) : 170;
}

/** iOS `VoiceCallMetrics.expandedHeroHeight`, from the top edge of the screen. */
export function heroHeight(width: number, height: number) {
  return width > 0 ? Math.min(width, Math.max(280, height * 0.46)) : 400;
}

/** The phone's screen, which the mobile workspace fills. */
export function useViewportSize() {
  const read = () => ({ width: window.innerWidth, height: window.innerHeight });
  const [size, setSize] = useState(read);
  useEffect(() => {
    const update = () => setSize((previous) => {
      const next = read();
      return next.width === previous.width && next.height === previous.height ? previous : next;
    });
    window.addEventListener("resize", update);
    return () => window.removeEventListener("resize", update);
  }, []);
  return size;
}

export const callMotion = "cubic-bezier(0.25, 1, 0.5, 1)";
export const callMotionMs = 360;

export type HeaderVoiceCall = ReturnType<typeof useHeaderVoiceCall>;

/**
 * `available`: the service can take calls. Otherwise the button asks `prepare` first (`useCallSetup`). `answered` is a
 * call the user accepted for this chat; `joined` clears it once the header has taken it.
 */
export function useHeaderVoiceCall(sessionID: string | undefined, { available, prepare, answered, outgoing, allowed, joined }: {
  outgoing?: string; allowed?: boolean;
  available: boolean; prepare: () => Promise<boolean>; answered?: AnsweredCall; joined?: () => void;
}) {
  const call = useVoiceCall(sessionID);
  const backgroundVoice = useBackgroundVoice();
  const showsAvatar = useShowsAvatar();
  const [open, setOpen] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const session = useRef(sessionID);
  session.current = sessionID;
  const { show, view: toast } = useToast();
  const { phase, message, speaking } = call.view;
  const inCall = phase === "microphone" || phase === "dialing" || phase === "active";
  const latest = useRef({ open, phase });
  latest.current = { open, phase };

  const fold = () => { setOpen(false); setExpanded(false); };

  // iOS `handleVoiceCallPhaseChange`: a failed or unconfirmed call folds the header and says why, also after
  // the user hung up; an ended one folds
  // and shows the service's closing message, if any.
  useEffect(() => {
    if (phase === "failed") { fold(); show(message ?? "语音连接失败"); }
    else if (phase === "unconfirmed") { fold(); show(message ?? "暂时无法确认通话结束。"); }
    else if (phase === "ended" && latest.current.open) { fold(); if (message) show(message); }
    // Reacts to the phase only; the message belongs to it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [phase]);

  // A warning during the call (playback backlog, a passing service error) is a toast, not standing text.
  useEffect(() => {
    if (latest.current.open && latest.current.phase === "active" && message) show(message);
  }, [message]);

  // Another chat, or none: the hook has already ended the call; the header folds back.
  useEffect(() => { fold(); }, [sessionID]);

  // Consume the menu request once, after switching out of an app or archived chat.
  useEffect(() => {
    if (outgoing === undefined) return;
    joined?.();
    if (answered || open || inCall || document.hidden) return;
    if (allowed && sessionID === outgoing) start();
    else show("当前无法发起通话，请检查服务连接");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [outgoing]);

  // The page may still have been opening the call's chat when the user answered.
  useEffect(() => {
    if (!answered || answered.sessionId !== sessionID) return;
    joined?.();
    setOpen(true);
    void call.start(answered.id);
    // Each accepted call is joined once.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [answered, sessionID]);

  useWakeLock(inCall);

  // 后台语音 off: hiding the page (another tab, minimised, locked) ends the call. The reason waits for the return.
  useEffect(() => {
    if (!inCall || backgroundVoice) return;
    const leave = () => {
      if (!document.hidden) return;
      document.addEventListener("visibilitychange", () => show("离开页面后通话已结束。"), { once: true });
      fold();
      void call.hangUp();
    };
    document.addEventListener("visibilitychange", leave);
    return () => document.removeEventListener("visibilitychange", leave);
  }, [inCall, backgroundVoice, call]);

  function start() {
    if (available || phase === "unconfirmed") { dial(); return; }
    const asked = sessionID;
    void prepare().then((ready) => { if (ready && session.current === asked) dial(); });
  }

  function dial() {
    if (open || inCall || phase === "stopping") return;
    if (phase === "unconfirmed") {
      // iOS `retryEndConfirmation`: the earlier call has to be settled before another one.
      setOpen(true);
      void call.recheckEnd().then((ended) => { if (ended) show("上一通电话已结束，可以重新拨打。"); });
      return;
    }
    if (needsHTTPS()) return;
    const blocked = microphoneUnavailable();
    if (blocked) { show(blocked); return; }
    setOpen(true);
    void call.start();
  }

  function end() {
    fold();
    void call.hangUp();
  }

  return {
    // Without an avatar the call shows only the name plate, and there is nothing to enlarge.
    open, expanded: expanded && showsAvatar, showsAvatar, inCall, speaking: open ? speaking : undefined,
    active: phase === "active", muted: call.muted,
    start, end, toggleMute: call.toggleMute, toggleExpanded: () => setExpanded((value) => !value),
    toast, notify: show,
  };
}

/** Keeps the screen on during a call: a phone that locks itself hides the page, which would end the call. */
function useWakeLock(active: boolean) {
  useEffect(() => {
    if (!active || !navigator.wakeLock) return;
    let released = false;
    let lock: WakeLockSentinel | undefined;
    // The browser drops the lock whenever the page is hidden.
    const acquire = () => {
      if (document.hidden) return;
      navigator.wakeLock.request("screen").then((next) => {
        if (released) void next.release();
        else lock = next;
      }).catch(() => undefined);
    };
    acquire();
    document.addEventListener("visibilitychange", acquire);
    return () => {
      released = true;
      document.removeEventListener("visibilitychange", acquire);
      void lock?.release();
    };
  }, [active]);
}

/**
 * iOS `VoiceCallMenuPill`: one glass capsule, a 44 px phone button at rest that grows down to 132 px during a call
 * — red hang-up, mute (red when muted, faded until the call is connected) and resize — and folds back on hang-up. There
 * is no resize without an avatar.
 */
export function VoiceCallControl({ call, allowed, small = false }: {
  call: HeaderVoiceCall; allowed: boolean;
  /** The desktop header's 36 px controls instead of the phone's 44 px. At rest they also say 通话 where the header is wide enough. */
  small?: boolean;
}) {
  const { open } = call;
  const cell = small ? "size-9" : "size-11";
  const fold = "motion-safe:transition-[opacity,scale,translate] motion-safe:duration-[340ms]";
  return (
    <div data-testid="voice-call-control"
      style={{ transitionTimingFunction: callMotion }}
      className={cn(small ? cn(headerCapsule, "motion-safe:transition-[height,width]") : cn(glassSurface, "bg-card/60 motion-safe:transition-[height]"),
        "pointer-events-auto relative overflow-hidden motion-safe:duration-[340ms]",
        small ? cn("w-9", !open && "@min-[560px]/chat-header:w-[82px]") : "w-11", !open ? (small ? "h-9" : "h-11") : call.showsAvatar ? (small ? "h-[108px]" : "h-[132px]") : (small ? "h-[72px]" : "h-[88px]"))}>
      <button type="button" aria-label={open ? "结束语音" : "语音通话"} title={!open && !allowed ? "语音通话暂不可用" : undefined}
        data-testid={open ? "voice-call-end" : "voice-call-start"} disabled={!open && !allowed}
        onPointerDown={tapHaptic} onClick={() => {
          if (open) { call.end(); return; }
          // The phone's keyboard goes down first, as on iOS.
          if (!small && document.activeElement instanceof HTMLElement) document.activeElement.blur();
          call.start();
        }}
        className={cn("relative grid place-items-center text-[#101010]", cell, small && !open && "before:absolute before:inset-y-0 before:start-0 before:w-[82px]", "touch-manipulation active:opacity-60 disabled:opacity-45 dark:text-[#f4f4f4]")}>
        <PhoneIcon style={{ transitionTimingFunction: callMotion }}
          className={cn("absolute", small ? "size-5.5" : "size-[26px]", fold, open ? "scale-[0.65] opacity-0" : "opacity-100")} />
        {small && <span aria-hidden="true" style={{ transitionTimingFunction: callMotion }} className={cn("absolute start-9 text-base leading-5 font-medium whitespace-nowrap", fold, open ? "opacity-0" : "opacity-100")}>通话</span>}
        <PhoneDownIcon className={cn("absolute text-destructive", small ? "size-5.5" : "size-[26px]", fold, open ? "opacity-100" : "scale-[0.65] opacity-0")} />
      </button>
      <div aria-hidden={!open || undefined} inert={!open} className="flex flex-col">
        <button type="button" aria-label={call.muted ? "取消静音" : "静音"} aria-pressed={call.muted} data-testid="voice-call-mute"
          disabled={!open || !call.active} onPointerDown={tapHaptic} onClick={call.toggleMute} style={{ transitionTimingFunction: callMotion }}
          className={cn("grid place-items-center touch-manipulation active:opacity-60", cell, fold,
            call.muted ? "text-destructive" : "text-foreground",
            open ? (call.active ? "opacity-100" : "opacity-[0.42]") : "-translate-y-4 scale-[0.65] opacity-0")}>
          <MicGlyph muted={call.muted} className={small ? "size-5.5" : "size-[26px]"} />
        </button>
        {call.showsAvatar && <button type="button" aria-label={call.expanded ? "还原大小" : "放大助理"} data-testid="voice-call-resize"
          disabled={!open} onPointerDown={tapHaptic} onClick={call.toggleExpanded} style={{ transitionTimingFunction: callMotion }}
          className={cn("grid place-items-center text-foreground touch-manipulation active:opacity-60", cell, fold,
            open ? "opacity-100" : "-translate-y-7 scale-[0.65] opacity-0")}>
          {call.expanded ? <Minimize2 aria-hidden="true" className="size-5" strokeWidth={2} /> : <Maximize2 aria-hidden="true" className="size-5" strokeWidth={2} />}
        </button>}
      </div>
    </div>
  );
}

/** The theme's microphone; muted, a slash crosses it with a clear gap on both sides, whatever the theme draws. */
function MicGlyph({ muted, className }: { muted: boolean; className: string }) {
  return <span aria-hidden="true" className={cn("relative block", className)}>
    <Mic className={cn("size-full", muted && "[mask-image:linear-gradient(45deg,#000_calc(50%_-_10.4%/2),transparent_0_calc(50%_+_10.4%/2),#000_0)]")} />
    {muted && <svg viewBox="0 0 26 26" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" className="absolute inset-0 size-full">
      <path d="M4.5 4.5L21.5 21.5" />
    </svg>}
  </span>;
}

type HeroState = "off" | "entering" | "on" | "leaving";

/**
 * The enlarged call portrait (iOS expanded `AssistantPortrait`): it grows out of the large circle to the full width
 * of the screen from its top edge, with 32 px bottom corners and a soft shadow, and shrinks back into the circle.
 */
export function CallHero({ shown, avatar, width, height, diameter, speaking, onSettled }: {
  shown: boolean; avatar: Avatar; width: number; height: number; diameter: number;
  speaking: boolean; onSettled: (visible: boolean) => void;
}) {
  const [state, setState] = useState<HeroState>(shown ? "entering" : "off");
  const settled = useRef(onSettled);
  settled.current = onSettled;

  useLayoutEffect(() => {
    if (shown && (state === "off" || state === "leaving")) setState("entering");
    if (!shown && (state === "on" || state === "entering")) setState("leaving");
  }, [shown, state]);

  useEffect(() => {
    if (state !== "entering") return;
    // One frame at the circle's place, then the full-width frame, so the change is animated.
    const frame = requestAnimationFrame(() => requestAnimationFrame(() => setState("on")));
    return () => cancelAnimationFrame(frame);
  }, [state]);

  useEffect(() => {
    if (state === "on") settled.current(true);
    if (state !== "leaving") return;
    const timer = window.setTimeout(() => { setState("off"); settled.current(false); }, callMotionMs);
    return () => window.clearTimeout(timer);
  }, [state]);

  if (state === "off") return null;
  const full = state === "on";
  const hero = heroHeight(width, height);
  const style: CSSProperties = full
    ? { left: 0, top: 0, width, height: hero, borderRadius: "0 0 32px 32px" }
    : { left: (width - diameter) / 2, top: "var(--top-inset)", width: diameter, height: diameter, borderRadius: diameter / 2 };
  return <div aria-hidden="true" {...avatarChrome} data-testid="voice-call-hero" style={{ ...style, transitionTimingFunction: callMotion }}
    className={cn("pointer-events-none absolute z-0 overflow-hidden motion-safe:transition-[left,top,width,height,border-radius,box-shadow] motion-safe:duration-[360ms]",
      full && "shadow-[0_4px_14px_#0000001a] dark:shadow-[0_4px_14px_#00000061]")}>
    <AvatarPortrait avatar={avatar} status={speaking ? "responding" : undefined} className="size-full" />
  </div>;
}
