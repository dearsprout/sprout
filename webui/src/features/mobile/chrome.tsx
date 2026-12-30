import { AssistantGlyph, SquareStack } from "@/components/ui/icons";
import { useEffect, useRef, useState } from "react";
import type { CSSProperties, PointerEvent as ReactPointerEvent, ReactNode, Ref } from "react";
import type { AssistantStatus, Avatar, Identity } from "@/client/api";
import { AppIcon } from "@/features/apps/app-icon";
import { GlassIcon } from "@/components/ui/glass-icon";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { tapHaptic } from "@/lib/haptics";
import { glassPress, glassSurface, nameplateSurface } from "@/components/ui/glass";
import { AvatarPortrait } from "@/features/identity/portrait";
import { portraitSizeMetrics, useHeaderPortraitSize, usePortraitPlacement } from "@/lib/browser-theme";
import { term } from "@/lib/skin-theme";
import { AssistantDetailsButton, HeaderControls } from "@/components/ui/header-controls";
import { ConnectionLabel } from "@/components/ui/feedback";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { PhoneIcon } from "@/components/ui/phone-icon";
import { avatarChrome } from "@/components/ui/toast";
import { cn } from "@/lib/utils";
import { lensTravel, slotApp, slotTab } from "./tab-layout";
import { CallHero, callMotion, compactDiameter, useViewportSize, VoiceCallControl } from "@/features/voice/call-chrome";
import type { HeaderVoiceCall } from "@/features/voice/call-chrome";
import type { BuiltInTab, TabSlot } from "./tab-layout";

/**
 * What the tab bar takes from the bottom of a page: 62 px plus the gap under it. The gap equals the 20 px at its sides;
 * the iPhone's home indicator fits in it, and only a taller system bar pushes the tab bar up.
 */
export const tabBarDock = "calc(62px + max(20px, env(safe-area-inset-bottom) - 14px))";

/** The five built-in pages; `TabIcon` draws their iOS `WorkspaceTab.glyph`. */
export const mobileTabs = [
  { id: "chat", label: "主聊" },
  { id: "feed", get label() { return term.feed; } },
  { id: "ideas", get label() { return term.idea; } },
  { id: "goals", get label() { return term.goal; } },
  { id: "library", get label() { return term.library; } },
] as const satisfies readonly { id: string; label: string }[];

export type MobileTab = (typeof mobileTabs)[number]["id"];

export function Portrait({ large = false, avatar, status }: { large?: boolean; avatar: Avatar; status?: AssistantStatus["status"] }) {
  return <AvatarPortrait avatar={avatar} status={status} className={large ? "size-[88px]" : "size-[68px]"} />;
}

export function MobileHeader({ tab, menu, profile, profileTrigger, showsCall, call, voice, sideOptions, more, moreOpen, goalOptions, identity, activity, status, workKind, recovery }: {
  tab: MobileTab;
  menu: () => void;
  profile: () => void;
  profileTrigger: Ref<HTMLButtonElement>;
  showsCall: boolean;
  call?: () => void;
  /** The in-place voice call of the chat (iOS `VoiceCallTrailingControl`); `allowed` greys the phone when off. */
  voice?: { call: HeaderVoiceCall; allowed: boolean };
  sideOptions?: ReactNode;
  more: () => void;
  moreOpen: boolean;
  goalOptions?: ReactNode;
  identity: Identity;
  activity?: ReactNode;
  status?: AssistantStatus["status"];
  workKind?: string;
  recovery: ReturnType<typeof useConnectionRecovery>;
}) {
  const size = useHeaderPortraitSize();
  const placement = usePortraitPlacement();
  const metrics = portraitSizeMetrics(size);
  const viewport = useViewportSize();
  const [heroUp, setHeroUp] = useState(false);
  const voiceCall = tab === "chat" ? voice?.call : undefined;
  // iOS `AssistantHeader` in voice mode: the portrait grows to a ~170 px circle with the plate under it; enlarged, it spans the top of the screen and the plate becomes a pill at the top.
  const voiceMode = Boolean(voiceCall?.open);
  // The corner avatar comes up to the header for a call; a hidden one leaves only the buttons.
  const hidden = placement === "hidden" || (placement === "corner" && !voiceMode);
  const expandedCall = voiceMode && Boolean(voiceCall?.expanded);
  const callDiameter = compactDiameter(viewport.width);
  const diameter = voiceMode ? callDiameter : metrics.diameter;
  // iOS draws the plate at the large size during a call.
  const plate = voiceMode ? portraitSizeMetrics("large") : metrics;
  const plateTop = expandedCall ? 6 : diameter - plate.overlap;
  const speaking = voiceCall?.speaking === "assistant";
  const caption = recovery.phase ? <ConnectionLabel phase={recovery.phase} /> : hidden || speaking ? undefined : activity;
  // As on iOS: centred between the edges, or between the buttons where a call and a menu take the middle.
  const noticeInRow = tab === "chat" && showsCall && Boolean(sideOptions) && viewport.width < 454;
  const morph = { transitionTimingFunction: callMotion } as const;
  return (
    <header data-testid="sprout-mobile-header" className={cn("pointer-events-none absolute inset-x-0 top-0 z-20 bg-linear-to-b from-[#f8f8f8]/95 dark:from-[#171717]/95 via-[#f8f8f8]/60 dark:via-[#171717]/60 to-[#f8f8f8]/0 dark:to-[#171717]/0 px-6 pt-[var(--top-inset)]",
      "h-[calc(var(--top-inset)+var(--header-height))]")}
      style={{ "--header-height": `${metrics.headerHeight + (caption ? 18 : 8)}px` } as import("react").CSSProperties}>
      {voiceCall && <CallHero shown={expandedCall} avatar={identity.avatar} width={viewport.width} height={viewport.height}
        diameter={callDiameter} speaking={speaking} onSettled={setHeroUp} />}
      <div className="relative z-10 flex items-start justify-between">
        <Button type="button" aria-label="打开侧边栏" onClick={() => tapFeedback(menu)} variant="glass"
          className="pointer-events-auto size-11 bg-white/60 p-0 text-[#101010] dark:bg-[#262626]/60 dark:text-[#f4f4f4]">
          <Glyph name="menu" size={26} />
        </Button>
        {hidden ? caption && <div className={cn("flex justify-center", noticeInRow ? "min-w-0 flex-1 px-2" : "absolute start-1/2 top-0 w-max max-w-[min(38vw,240px)] -translate-x-1/2")}>
          <div data-testid="header-notice" {...avatarChrome}
            className={cn(nameplateSurface, "pointer-events-auto flex min-h-11 min-w-0 items-center rounded-full px-3.5 text-center text-[13px] leading-4 [&>*]:truncate [&>p]:mt-0")}
            onClick={recovery.phase ? () => recovery.retry() : undefined}>{caption}</div>
        </div>
        : <div {...avatarChrome} className={cn("absolute start-1/2 top-0 isolate flex -translate-x-1/2 flex-col items-center", !voiceMode && "max-w-[min(45vw,155px)]")}
          style={voiceMode ? { maxWidth: Math.max(callDiameter, 155) } : undefined}>
          {caption && <span aria-hidden="true" style={{ top: plateTop, ...morph }}
            className={cn(nameplateSurface, "absolute inset-x-0 bottom-0 rounded-[16px] motion-safe:transition-[top] motion-safe:duration-[360ms]")} />}
          <button ref={placement === "top" ? profileTrigger : undefined} aria-label="助理详情" aria-haspopup="dialog"
            type="button" onClick={() => { if (recovery.phase) recovery.retry(); tapFeedback(profile); }} tabIndex={voiceMode ? -1 : undefined}
            className={cn("relative z-10 flex max-w-full flex-col items-center rounded-[32px] outline-offset-4 focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400",
              voiceMode ? "pointer-events-none" : "pointer-events-auto")}>
            <span data-slot="profile-anchor" style={{ width: diameter, height: expandedCall ? 0 : diameter, ...morph }}
              className={cn("relative z-10 block shrink-0 overflow-hidden rounded-full motion-safe:transition-[width,height] motion-safe:duration-[360ms]",
                (expandedCall || heroUp) && "invisible")}>
              <AvatarPortrait avatar={identity.avatar} className="size-full"
                {...(voiceMode ? { status: speaking ? "responding" as const : undefined } : { status, workKind })} />
            </span>
            <span style={{ marginTop: expandedCall ? 6 : -plate.overlap, minHeight: caption ? 0 : expandedCall ? 32 : plate.plateHeight, ...morph }}
              className={cn(caption ? "pt-[5px]" : nameplateSurface, "flex max-w-full flex-col items-center justify-center px-[12.5px] motion-safe:transition-[margin-top,min-height] motion-safe:duration-[360ms]",
                caption ? "rounded-[16px]" : "rounded-full")}>
              <span title={identity.name} className="block max-w-full truncate text-[15px] leading-5 font-semibold">{identity.name}</span>
            </span>
          </button>
          {caption && <div className="pointer-events-auto relative max-w-full px-[13px] pt-px pb-[5px] text-center text-[12px] leading-4 [&>p]:mt-0">{caption}</div>}
        </div>}
        <HeaderControls>
          {tab !== "chat" ? undefined : showsCall && (voice ? <VoiceCallControl call={voice.call} allowed={voice.allowed} />
            : <GlassIcon label="语音通话" title={call ? "语音通话" : "语音通话暂不可用"} icon={PhoneIcon} iconSize={26} action={call} />)}
          {tab === "chat" ? !voiceMode && sideOptions : tab === "goals" ? goalOptions : tab === "ideas" ? undefined
            : <GlassIcon label={tab === "feed" ? `${term.feed}设置` : "更多选项"} glyph={tab === "feed" ? "sliders" : "more"}
              action={more} expanded={moreOpen} />}
          {placement === "hidden" && !voiceMode && <AssistantDetailsButton ref={profileTrigger} name={identity.name} open={profile} />}
        </HeaderControls>
      </div>
    </header>
  );
}

function tapFeedback(action: () => void) {
  tapHaptic();
  action();
}

/**
 * The tab bar floats over the page, which scrolls behind it and leaves `--sprout-dock` free at its end. Content is
 * replaced in place; only the selection lens moves. The lens leaves the old
 * slot as an enlarged, clear glass drop that slightly overshoots the bar, bends the icons it passes and
 * settles into the solid selection after it lands (about 150 ms between neighbours).
 *
 * Pressing a slot and sliding across the bar carries the lens with the finger; lifting over a slot
 * selects it once, lifting outside the bar or a cancelled touch returns the lens to the current slot.
 * A drag commits when the finger lifts.
 * Keyboard and assistive activation use the buttons' click.
 */
export function MobileTabs({ slots, active, select, appTitle, assistant }: {
  slots: readonly TabSlot[];
  active: TabSlot;
  select: (slot: TabSlot) => void;
  appTitle: (id: string) => string;
  /** The assistant's own round glass button after the bar. During a call the avatar is in the header, so an icon stands in. */
  assistant?: { avatar: Avatar; name: string; status?: AssistantStatus["status"]; workKind?: string; calling: boolean; trigger: Ref<HTMLButtonElement>; open: () => void };
}) {
  const [preview, setPreview] = useState<TabSlot>();
  const press = useRef<number>(undefined);
  const selectedAt = useRef(-Infinity);
  const lit = preview ?? active;
  const litIndex = Math.max(0, slots.indexOf(lit));
  const lens = useTabLens(litIndex, Boolean(preview));

  function slotAt(event: ReactPointerEvent<HTMLElement>) {
    const element = document.elementFromPoint(event.clientX, event.clientY)?.closest<HTMLElement>("[data-mobile-slot]");
    return element && event.currentTarget.contains(element) ? element.dataset.mobileSlot as TabSlot : undefined;
  }

  function end(event: ReactPointerEvent<HTMLElement>, commit: boolean) {
    if (press.current !== event.pointerId) return;
    press.current = undefined;
    const target = commit ? slotAt(event) : undefined;
    setPreview(undefined);
    if (!target) return;
    selectedAt.current = performance.now();
    select(target);
  }

  return (
    <div data-transition="tabs" className="pointer-events-none absolute inset-x-0 bottom-0 z-20 flex gap-2 px-5 pb-[max(20px,env(safe-area-inset-bottom)_-_14px)]">
      <nav data-testid="sprout-mobile-tabs" data-glass-bottom aria-label="导航" data-pressing={preview ? "" : undefined}
        style={{ "--slots": `repeat(${slots.length}, minmax(0, 1fr))`, "--slot-width": `calc((100% - 10px) / ${slots.length})` } as CSSProperties}
        className={cn(glassSurface, "pointer-events-auto relative grid h-[62px] min-w-0 flex-1 touch-none grid-cols-(--slots) overflow-visible bg-[#fefefe]/70 px-[5px] py-1 select-none dark:bg-[#1a1a1a]/70")}
        onPointerDown={(event) => {
          if (!event.isPrimary || event.button !== 0) return;
          const target = slotAt(event);
          if (!target) return;
          press.current = event.pointerId;
          // Follow the pointer across the bar, even past its edges, until it is released.
          event.currentTarget.setPointerCapture(event.pointerId);
          setPreview(target);
        }}
        onPointerMove={(event) => {
          if (press.current !== event.pointerId) return;
          // Outside the bar the lens returns to the current slot; releasing there selects nothing.
          setPreview(slotAt(event) ?? active);
        }}
        onPointerUp={(event) => end(event, true)}
        onPointerCancel={(event) => end(event, false)}
        onLostPointerCapture={(event) => end(event, false)}>
        <span aria-hidden="true" data-testid="sprout-mobile-tab-lens" data-lens-moving={lens.moving || undefined} data-lens-index={litIndex}
          style={{ translate: `${litIndex * 100}% 0`, transitionDuration: lens.duration }}
          className={cn("pointer-events-none absolute start-[5px] top-1 bottom-1 z-0 w-(--slot-width) rounded-full",
            // A page that is only in the sidebar has no place in the bar.
            !slots.includes(lit) && "hidden",
            "motion-safe:transition-[translate] motion-safe:ease-[cubic-bezier(0.3,0.95,0.35,1)] motion-reduce:transition-none")}>
          <span className={cn("absolute inset-0 rounded-full border border-transparent opacity-0",
            "motion-safe:transition-[opacity,scale,border-color,background-color] motion-safe:duration-[260ms] motion-safe:ease-out",
            // Glass drop: clear, larger than the slot and taller than the bar while it travels.
            "motion-safe:data-[on]:opacity-100 motion-safe:data-[on]:scale-x-[1.1] motion-safe:data-[on]:scale-y-[1.24] motion-safe:data-[on]:duration-100",
            "data-[on]:border-white/85 data-[on]:bg-white/30 data-[on]:shadow-[inset_0_0_0_1px_#ffffff66,0_6px_18px_#1111121f] data-[on]:backdrop-blur-[2px] data-[on]:backdrop-saturate-150",
            "dark:data-[on]:border-white/40 dark:data-[on]:bg-white/12")} data-on={lens.moving || undefined} />
          <span className={cn("absolute inset-0 rounded-full bg-[#ececec] dark:bg-[#3b3b3b] motion-safe:transition-opacity motion-safe:duration-[260ms] motion-safe:ease-out",
            lens.moving && "motion-safe:opacity-0 motion-safe:duration-75")} />
        </span>
        {slots.map((slot, index) => {
          const tab = slotTab(slot);
          const app = slotApp(slot);
          const label = tab ? tabLabel(tab) : appTitle(app ?? "");
          const current = slot === active;
          return (
            <Button key={slot} type="button" variant="quiet" aria-label={label} title={label} aria-pressed={current} aria-current={current ? "page" : undefined}
              data-mobile-slot={slot} data-mobile-tab={tab} data-testid={tab ? `sprout-mobile-tab-${tab}` : "sprout-mobile-tab-app"} data-lit={lit === slot || undefined}
              data-refract={lens.passes(index) || undefined}
              className={cn(glassPress, "relative z-10 h-full min-w-0 rounded-full p-0 text-[#101010] hover:bg-transparent dark:text-[#f4f4f4] dark:hover:bg-transparent",
                "[&>*]:motion-safe:transition-[scale] [&>*]:motion-safe:duration-150 data-[refract]:[&>*]:motion-safe:scale-x-[1.16] data-[refract]:[&>*]:motion-safe:scale-y-[1.08]")}
              onClick={(event) => {
                // A pointer press was already handled on release; only keyboard and assistive clicks remain.
                if (event.detail !== 0 && performance.now() - selectedAt.current < 600) return;
                if (event.detail !== 0 && press.current !== undefined) return;
                select(slot);
              }}>
              {/* The desktop rail's icon; an app slot shows the app's icon, or the square.on.square symbol until it loads. */}
              {tab ? <TabIcon tab={tab} /> : <AppIcon appID={app ?? ""} className="size-[26px]" fallback={<SquareStack aria-hidden="true" className="size-[22px]!" strokeWidth={1.7} />} />}
            </Button>
          );
        })}
      </nav>
      {assistant && <button ref={assistant.trigger} type="button" aria-label="助理详情" title={assistant.name || "助理详情"} aria-haspopup="dialog" data-testid="assistant-corner"
        onPointerDown={tapHaptic} onClick={assistant.open}
        className={cn(glassSurface, glassPress, "pointer-events-auto grid size-[62px] shrink-0 place-items-center rounded-full bg-[#fefefe]/70 p-0 text-[#101010] outline-offset-2 select-none focus-visible:outline-2 focus-visible:outline-sky-700 dark:bg-[#1a1a1a]/70 dark:text-[#f4f4f4] dark:focus-visible:outline-sky-400")}>
        <span data-slot="profile-anchor" className="grid size-[52px] place-items-center overflow-hidden rounded-full">
          {assistant.calling ? <AssistantGlyph aria-hidden="true" className="size-[26px]" strokeWidth={1.7} />
            : <AvatarPortrait avatar={assistant.avatar} status={assistant.status} workKind={assistant.workKind} className="size-full" />}
        </span>
      </button>}
    </div>
  );
}

/**
 * Tracks the lens between slots. While it travels (and while a finger holds it) it is drawn as glass;
 * after it lands the glass fades back into the solid selection. Reduced motion jumps directly.
 */
function useTabLens(index: number, held: boolean) {
  const [state, setState] = useState({ index, from: index, travelling: false, duration: "0ms" });
  const timer = useRef<number>(undefined);
  if (state.index !== index) {
    const reduce = typeof window !== "undefined" && window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    const travel = reduce ? 0 : lensTravel(state.index, index);
    setState({ index, from: state.index, travelling: travel > 0, duration: `${travel}ms` });
  }
  useEffect(() => {
    if (!state.travelling) return;
    window.clearTimeout(timer.current);
    const travel = Number.parseFloat(state.duration);
    // Keep the glass a moment after landing, then let it fade.
    timer.current = window.setTimeout(() => setState((current) => current.index === state.index
      ? { ...current, travelling: false, from: current.index } : current), travel + 60);
    return () => window.clearTimeout(timer.current);
  }, [state.index, state.travelling, state.duration]);
  const low = Math.min(state.from, state.index);
  const high = Math.max(state.from, state.index);
  return {
    moving: state.travelling || held,
    duration: state.duration,
    passes: (slot: number) => state.travelling && state.from !== state.index && slot >= low && slot <= high && slot !== state.from,
  };
}

function tabLabel(tab: BuiltInTab) {
  return mobileTabs.find((item) => item.id === tab)?.label ?? tab;
}

/** A built-in page's icon: its iOS tab glyph at 26 points. */
export function TabIcon({ tab, className }: { tab: BuiltInTab; className?: string }) {
  return <Glyph name={`tab.${tab}`} size={26} className={className} />;
}
