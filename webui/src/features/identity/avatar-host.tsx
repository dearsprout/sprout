import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import type { AssistantStatus, Avatar } from "@/client/api";
import { cn } from "@/lib/utils";
import { AvatarPortrait } from "./portrait";
import { avatarFade, avatarMoveFades, boxOf, stepAvatarSpring } from "./avatar-spring";
import type { AvatarBox } from "./avatar-spring";

/**
 * The desktop draws the assistant once: when the place asking for it changes — the assistant panel (128 pt),
 * the chat header or its bottom corner (56 pt) or the rail top (48 pt), highest priority first — the avatar springs or fades across (see
 * `avatar-spring.ts`). Here each place is an `AvatarStage` that shows the avatar itself while it holds it; during a
 * move a fixed copy above the page carries it from the old place to the new one, then hands it back. So clicks,
 * badges and stacking at rest stay exactly as each place draws them.
 */
type StageVariant = "rail" | "nameplate" | "corner" | "panel";
type Stage = { id: string; priority: number; variant: StageVariant; element: HTMLElement };
type Registry = { register: (stage: Stage) => () => void; activeId?: string; landedId?: string; avatar?: Avatar; status?: AssistantStatus };

const StageContext = createContext<Registry | null>(null);

/** The rail, chat page and panel ask in this order; the highest wins. */
export const avatarStagePriority = { rail: 200, nameplate: 300, corner: 300, panel: 400 } as const;

/** Each place's frame around the picture: a soft shadow on the rail, a white ring in the chat header. */
const frames: Record<StageVariant, string> = {
  rail: "shadow-[0_2px_8px_#11111214]",
  nameplate: "bg-white shadow-[0_2px_8px_#11111214] ring-2 ring-white dark:bg-[#2a2a2c] dark:ring-[#2a2a2c]",
  corner: "",
  panel: "",
};

export function AvatarStageProvider({ avatar, status, children }: { avatar?: Avatar; status?: AssistantStatus; children: ReactNode }) {
  const [stages, setStages] = useState<ReadonlyMap<string, Stage>>(() => new Map());
  const [landedId, setLandedId] = useState<string>();
  const register = useCallback((stage: Stage) => {
    setStages((current) => new Map(current).set(stage.id, stage));
    return () => setStages((current) => {
      if (current.get(stage.id) !== stage) return current;
      const next = new Map(current);
      next.delete(stage.id);
      return next;
    });
  }, []);
  const active = useMemo(() => [...stages.values()].sort((a, b) => b.priority - a.priority)[0], [stages]);
  const value = useMemo(() => ({ register, activeId: active?.id, landedId, avatar, status }), [register, active?.id, landedId, avatar, status]);
  return <StageContext.Provider value={value}>
    {children}
    <AvatarHost stage={active} avatar={avatar} status={status} land={setLandedId} />
  </StageContext.Provider>;
}

/** True while the shared avatar belongs to this place (or when there is no shared avatar, e.g. on phones). */
export function useAvatarStageActive(id: string) {
  const registry = useContext(StageContext);
  return !registry || registry.activeId === id;
}

/**
 * A place for the shared avatar, sized by `className`. It draws the avatar while it holds it and stays an empty box
 * while the avatar is elsewhere or on its way. Without a provider (the phone layout) it shows `fallback` instead.
 */
export function AvatarStage({ id, variant, className, fallback }: { id: string; variant: StageVariant; className?: string; fallback?: ReactNode }) {
  const registry = useContext(StageContext);
  const node = useRef<HTMLSpanElement>(null);
  const register = registry?.register;
  useLayoutEffect(() => {
    if (!register || !node.current) return;
    return register({ id, variant, priority: avatarStagePriority[variant], element: node.current });
  }, [register, id, variant]);
  if (!registry) return <>{fallback}</>;
  const landed = registry.landedId === id;
  return <span ref={node} data-avatar-stage={id} data-avatar-landed={landed || undefined}
    className={cn("block overflow-hidden rounded-full", className, landed && frames[variant])}>
    {landed && <AvatarPortrait avatar={registry.avatar} status={registry.status?.status} workKind={registry.status?.workKind} className="size-full" />}
  </span>;
}

/** Re-measures the target every frame for 900 ms after a change, and on any resize around it. */
const followMs = 900;

function AvatarHost({ stage, avatar, status, land }: { stage?: Stage; avatar?: Avatar; status?: AssistantStatus; land: (id?: string) => void }) {
  const host = useRef<HTMLDivElement>(null);
  const position = useRef<AvatarBox>(null);
  const velocity = useRef<AvatarBox>({ cx: 0, cy: 0, w: 0, h: 0 });
  const target = useRef<AvatarBox>(null);
  const opacity = useRef(0);
  const fade = useRef<{ to: 0 | 1; from: number; start: number; ms: number; then?: () => void }>(null);
  const followUntil = useRef(0);
  const frame = useRef(0);
  const last = useRef(0);
  const shown = useRef<Stage | undefined>(undefined);
  const landed = useRef(false);
  const [variant, setVariant] = useState<StageVariant>();

  const paint = useCallback(() => {
    const node = host.current;
    const box = position.current;
    if (!node) return;
    node.style.opacity = String(opacity.current);
    if (!box) return;
    node.style.transform = `translate3d(${box.cx - box.w / 2}px, ${box.cy - box.h / 2}px, 0)`;
    node.style.width = `${box.w}px`;
    node.style.height = `${box.h}px`;
  }, []);

  const measure = useCallback((element = shown.current?.element) => {
    if (!element?.isConnected) return undefined;
    const rect = element.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0 ? boxOf(rect) : undefined;
  }, []);

  const settle = useCallback((box: AvatarBox) => {
    position.current = { ...box };
    target.current = { ...box };
    velocity.current = { cx: 0, cy: 0, w: 0, h: 0 };
  }, []);

  /** Hand the avatar to its place and hide the travelling copy. */
  const touchDown = useCallback(() => {
    const current = shown.current;
    if (!current) return;
    landed.current = true;
    opacity.current = 0;
    fade.current = null;
    paint();
    land(current.id);
  }, [land, paint]);

  const tick = useCallback((now: number) => {
    frame.current = 0;
    const seconds = last.current ? (now - last.current) / 1000 : 1 / 60;
    last.current = now;
    const following = now < followUntil.current;
    if (following) {
      const next = measure();
      if (next) {
        if (landed.current) settle(next);
        else target.current = next;
      }
    }
    if (landed.current) {
      if (following) frame.current = requestAnimationFrame(tick);
      else last.current = 0;
      return;
    }
    const running = fade.current;
    if (running) {
      const progress = Math.min(1, (now - running.start) / running.ms);
      opacity.current = running.from + (running.to - running.from) * progress;
      if (progress >= 1) {
        fade.current = null;
        running.then?.();
      }
    }
    let resting = true;
    if (position.current && target.current) resting = stepAvatarSpring(position.current, velocity.current, target.current, seconds);
    paint();
    if (resting && !fade.current && shown.current && opacity.current === 1) {
      touchDown();
      last.current = 0;
      if (following) frame.current = requestAnimationFrame(tick);
      return;
    }
    if (!resting || fade.current || following) frame.current = requestAnimationFrame(tick);
    else last.current = 0;
  }, [measure, paint, settle, touchDown]);

  const wake = useCallback((follow = true) => {
    if (follow) followUntil.current = Math.max(followUntil.current, performance.now() + followMs);
    if (!frame.current) frame.current = requestAnimationFrame(tick);
  }, [tick]);

  const startFade = useCallback((to: 0 | 1, ms: number, then?: () => void) => {
    fade.current = { to, from: opacity.current, start: performance.now(), ms, then };
    wake(false);
  }, [wake]);

  // A new place: carry the avatar from where it was, by spring, or by fading out and in when the move is far.
  useLayoutEffect(() => {
    const previous = shown.current;
    shown.current = stage;
    // Mid-flight, carry on from where the copy is (keeping its speed); otherwise start at the old place.
    const flying = !landed.current && Boolean(position.current) && opacity.current > 0;
    const from = (flying ? position.current : previous && measure(previous.element)) ?? position.current ?? undefined;
    const next = stage ? measure(stage.element) : undefined;
    const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (stage && (!from || !next || reduce)) {
      // First placement, a place that is not laid out yet, or reduced motion: appear in place.
      if (next) settle(next);
      setVariant(stage.variant);
      touchDown();
      wake();
      return;
    }
    if (!from) return;
    // Take over from the old place in this frame, before it hides its own copy.
    landed.current = false;
    land(undefined);
    if (!flying) {
      settle(from);
      opacity.current = previous ? 1 : 0;
      fade.current = null;
    }
    paint();
    const outMs = previous?.variant === "panel" ? avatarFade.outFromPanel : avatarFade.out;
    if (!stage || !next) {
      startFade(0, outMs);
      return;
    }
    if (avatarMoveFades(from.cx, next.cx, window.innerWidth)) {
      startFade(0, outMs, () => {
        settle(measure() ?? next);
        setVariant(shown.current?.variant);
        startFade(1, avatarFade.in);
      });
    } else {
      setVariant(stage.variant);
      target.current = next;
      if (!previous) startFade(1, avatarFade.in);
    }
    wake();
  }, [stage, land, measure, paint, settle, startFade, touchDown, wake]);

  // Follow the place while the layout around it moves (window, drawer, panel, side-by-side chat).
  useEffect(() => {
    const element = stage?.element;
    if (!element) return;
    const follow = () => wake();
    const observer = new ResizeObserver(follow);
    for (let node: HTMLElement | null = element; node && node !== document.body; node = node.parentElement) observer.observe(node);
    window.addEventListener("resize", follow);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", follow);
    };
  }, [stage?.element, wake]);

  useEffect(() => () => { if (frame.current) cancelAnimationFrame(frame.current); }, []);

  return <div ref={host} aria-hidden="true" data-testid="avatar-host" data-avatar-flight={variant}
    className="pointer-events-none fixed top-0 left-0 z-40" style={{ opacity: 0, width: 0, height: 0 }}>
    <span className={cn("block size-full overflow-hidden rounded-full transition-[box-shadow,background-color] duration-200", variant && frames[variant])}>
      <AvatarPortrait avatar={avatar} status={status?.status} workKind={status?.workKind} className="size-full" />
    </span>
  </div>;
}
