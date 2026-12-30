import { Zap } from "@/components/ui/icons";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { ReactNode, RefObject } from "react";
import type { AssistantStatus, Identity, Session, Task } from "@/client/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { glassPress, glassSurface } from "@/components/ui/glass";
import { Glyph } from "@/components/ui/glyph";
import { KeptPane, useKeptPanes } from "@/components/ui/kept-panes";
import { PanelCenteredEmpty } from "@/components/ui/panel-states";
import { ConnectionLabel } from "@/components/ui/feedback";
import { avatarChrome } from "@/components/ui/toast";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { ApprovalsPanel } from "@/features/approvals/approvals";
import { MailboxPanel } from "@/features/mailbox/mailbox";
import { BrowserTasks } from "@/features/browser/browser-tasks";
import type { useConversation } from "@/features/chat/use-conversation";
import { AppearanceMenu } from "@/features/identity/appearance-menu";
import { AssistantActivity } from "@/features/identity/assistant-activity";
import { AvatarPortrait } from "@/features/identity/portrait";
import { useShowsAvatar } from "@/lib/browser-theme";
import { PersonaDocuments } from "@/features/identity/persona-documents";
import type { UpdateIdentity } from "@/features/identity/use-identity";
import { Tasks } from "@/features/tasks/tasks";
import { cn } from "@/lib/utils";
import { GlassIcon } from "@/components/ui/glass-icon";
import { Portrait } from "./chrome";
import { animateProfile, reverseProfileOpening } from "./profile-motion";
import type { Direction } from "./profile-motion";
import type { SettingsTab } from "@/features/settings/settings";

export type ProfileTab = "activity" | "approvals" | "browser" | "identity" | "mailbox";

// The panel reopens on the segment the user left it on (as on iOS), for this page's lifetime.
const profileMemory: { tab: ProfileTab } = { tab: "activity" };
export function lastProfileTab() {
  return profileMemory.tab;
}

export interface PanelProps {
  session?: Session;
  conversation: ReturnType<typeof useConversation>;
  modelOverride?: string;
  models: string[];
  identity: Identity;
  updateIdentity: UpdateIdentity;
  selectModel: (model: string) => void;
  close: () => void;
  editTask?: (task: Task) => void;
}

/** iOS `ProfileTab`: titles and glyphs. */
const profileTabs = [
  { id: "activity", label: "活动", glyph: "tasks" },
  { id: "approvals", label: "审批记录", glyph: "approval" },
  { id: "browser", label: "浏览器", glyph: "browser" },
  { id: "identity", label: "人设和记忆", glyph: "identity" },
  { id: "mailbox", label: "邮箱", glyph: "mail" },
] as const;

const profileHighlightPosition: Record<ProfileTab, string> = {
  activity: "translate-x-0",
  approvals: "translate-x-full rtl:-translate-x-full",
  browser: "translate-x-[200%] rtl:-translate-x-[200%]",
  identity: "translate-x-[300%] rtl:-translate-x-[300%]",
  mailbox: "translate-x-[400%] rtl:-translate-x-[400%]",
};

export function MobileProfile({ start, share, trigger, openSettings, editName, editAvatar, assistantStatus, recovery, openChat, ...props }: PanelProps & {
  openChat: (id: string) => boolean;
  start: ProfileTab;
  share: () => void;
  trigger: RefObject<HTMLButtonElement | null>;
  openSettings: (name: SettingsTab) => void;
  editName: () => void;
  editAvatar: () => void;
  assistantStatus?: AssistantStatus;
  recovery: ReturnType<typeof useConnectionRecovery>;
}) {
  const [tab, setTabState] = useState(start);
  const setTab = (next: ProfileTab) => {
    profileMemory.tab = next;
    setTabState(next);
  };
  // The highlight moves at once; pages mount on first visit and stay (R5-UI-09).
  const panes = useKeptPanes(tab, "");
  const [surface, setSurface] = useState<HTMLDivElement | null>(null);
  const content = useRef<HTMLDivElement>(null);
  const portrait = useRef<HTMLDivElement>(null);
  const overlay = useRef<HTMLDivElement>(null);
  const motion = useRef<Animation[]>([]);
  const closing = useRef(false);
  const movingFocus = useRef(false);

  const showsAvatar = useShowsAvatar();

  const play = useCallback((direction: Direction) => {
    const anchor = trigger.current?.querySelector('[data-slot="profile-anchor"]')?.getBoundingClientRect();
    if (!anchor?.width || !anchor.height || !surface?.animate || !content.current || !portrait.current || !overlay.current ||
        window.matchMedia("(prefers-reduced-motion: reduce)").matches) return [];
    return animateProfile(direction, surface, content.current, portrait.current, overlay.current, anchor);
  }, [surface, trigger]);

  useLayoutEffect(() => {
    motion.current = play("open");
    return () => motion.current.forEach((animation) => animation.cancel());
  }, [play]);

  useProfileDragDismiss(surface, () => {
    if (closing.current) return false;
    closing.current = true;
    return true;
  }, () => trigger.current?.querySelector('[data-slot="profile-anchor"]')?.getBoundingClientRect(), props.close);

  function dismiss() {
    if (closing.current) return;
    closing.current = true;
    const current = motion.current[0];
    if (current?.pending || current?.playState === "running") {
      reverseProfileOpening(motion.current);
    } else {
      motion.current.forEach((animation) => animation.cancel());
      motion.current = play("close");
    }
    const animation = motion.current[0];
    if (animation) {
      void animation.finished.then(props.close, () => {});
    } else {
      props.close();
    }
  }

  const menu = <AppearanceMenu container={surface} className={showsAvatar ? "absolute -end-1.5 -bottom-1.5" : "absolute start-full ms-2"}
    chooseAvatar={() => { movingFocus.current = true; editAvatar(); }}
    editName={() => { movingFocus.current = true; editName(); }} />;

  return (
    <Dialog open onOpenChange={(open) => !open && dismiss()}>
      <DialogContent motion={false} ref={setSurface} showCloseButton={false} data-testid="sprout-mobile-profile"
        overlayProps={{ ref: overlay, className: "bg-black/15 dark:bg-white/17" }}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          if (event.target instanceof HTMLElement) event.target.focus({ preventScroll: true });
        }}
        onCloseAutoFocus={(event) => {
          if (!closing.current && !movingFocus.current) return;
          event.preventDefault();
          if (!movingFocus.current) trigger.current?.focus({ preventScroll: true });
        }}
        className="inset-0 m-0 flex h-dvh max-h-none w-full max-w-none origin-top-left translate-x-0 translate-y-0 flex-col gap-0 overflow-hidden rounded-none bg-[#f8f8f8] dark:bg-[#171717] p-0 text-[#101010] dark:text-[#f4f4f4] shadow-none ring-0">
        <DialogTitle className="sr-only">助理详情</DialogTitle>
        <DialogDescription className="sr-only">查看 Sprout 的活动、身份和服务状态</DialogDescription>
        <div ref={portrait} aria-hidden="true" className="pointer-events-none absolute inset-x-0 top-0 z-10 aspect-square origin-top opacity-0">
          <AvatarPortrait avatar={props.identity.avatar} status={assistantStatus?.status} workKind={assistantStatus?.workKind} className="size-full rounded-none border-0" />
        </div>
        <div ref={content} className="flex size-full min-h-0 flex-col">
          <div className="relative flex shrink-0 flex-col items-center px-4 pt-[var(--bar-inset)]">
            <div className="absolute inset-x-0 top-0 flex justify-between px-4 pt-[var(--bar-inset)]">
              <GlassIcon label="关闭助理详情" glyph="close" glyphSize={24} action={dismiss} />
              <GlassIcon label="设置" glyph="gear" glyphSize={24} action={() => openSettings("root")} />
            </div>
            {showsAvatar ? <><div {...avatarChrome} className="relative mt-1.5">
              {recovery.phase ? <Button type="button" aria-label="重试连接" variant="quiet" size="icon" onClick={recovery.retry} className="size-auto rounded-full p-0 [&_svg]:size-2/5!">
                <Portrait large avatar={props.identity.avatar} />
              </Button> : <>
                <Portrait large avatar={props.identity.avatar} status={assistantStatus?.status} />
                {menu}
              </>}
            </div>
            <h2 className="mt-5 max-w-full truncate text-[22px] leading-7 font-black">{props.identity.name}</h2></>
              // The name moves up to the row of the close button, with the edit menu next to it.
              : <div className="relative flex min-h-11 max-w-[calc(100%-150px)] items-center"><h2 className="truncate text-[22px] leading-7 font-black">{props.identity.name}</h2>{menu}</div>}
            {recovery.phase ? <ConnectionLabel panel phase={recovery.phase} retry={showsAvatar ? undefined : recovery.retry} />
              // One line, as on iOS: what the assistant is doing while it works, the connection only when it is idle.
              : props.session && assistantStatus && assistantStatus.status !== "online"
              ? <AssistantActivity snapshot={assistantStatus} className="mt-1 text-center text-sm text-muted-foreground" />
              : <p role="status" className="mt-1 flex items-center gap-1.5 text-[17px] leading-6">
                <span className={props.conversation.connected ? "grid size-[18px] place-items-center rounded-full bg-[#22a94e] text-white" : "grid size-[18px] place-items-center rounded-full bg-[#a0a3a4] text-white"}>
                  <Zap className="size-3" aria-hidden="true" fill="currentColor" />
                </span>
                {props.session ? props.conversation.connected ? "已连接" : "正在连接" : "本机助理"}
              </p>}
          </div>
          <nav aria-label="助理选项卡" className={cn(glassSurface, "relative mx-[15px] mt-4 mb-2 grid h-[42px] shrink-0 grid-cols-5 bg-white/50 dark:bg-[#262626]/50")}>
            <span aria-hidden="true" className="pointer-events-none absolute inset-1.5">
              {/* The selection slides to the new segment in about 330 ms. */}
              <span data-testid="sprout-profile-highlight" className={cn("block h-full w-1/5 rounded-full bg-[#ececec] dark:bg-[#3b3b3b] motion-safe:transition-transform motion-safe:duration-[330ms] motion-safe:ease-[cubic-bezier(0.25,0.1,0.25,1)]", profileHighlightPosition[tab])} />
            </span>
            {profileTabs.map(({ id, label, glyph }) => (
              <Button key={id} type="button" variant="quiet" aria-label={label} title={label} aria-pressed={tab === id}
                className={cn(glassPress, "relative size-full min-w-0 rounded-full p-0 text-[#101010] dark:text-[#f4f4f4] hover:bg-transparent")} onClick={() => setTab(id)}>
                <Glyph name={glyph} size={22} weight="light" />
              </Button>
            ))}
          </nav>
          <div className="relative flex min-h-0 flex-1 flex-col" aria-busy={panes.pending || undefined}>
            {panes.visited.map((id) => <KeptPane key={`${panes.scope}:${id}`} active={id === panes.shown} label={profileTabs.find((item) => item.id === id)!.label}
              className="pt-2 pb-[max(16px,env(safe-area-inset-bottom))]">
              {id === "activity" && <MobileWork {...props} paused={Boolean(recovery.phase)} />}
              {id === "identity" && (
                <div className="flex flex-col gap-4 px-4 pb-6">
                  <PersonaDocuments identity={props.identity} updateIdentity={props.updateIdentity} connectionPaused={Boolean(recovery.phase)} />
                  <div className="flex flex-wrap gap-2">
                    <Button type="button" variant="secondary" size="sm" onClick={() => openSettings("model")}>模型</Button>
                    <Button type="button" variant="secondary" size="sm" onClick={() => openSettings("followups")}>主动跟进</Button>
                  </div>
                </div>
              )}
              {id === "approvals" && <div className="px-4 pb-5"><ApprovalsPanel sessionID={props.session?.id} openChat={openChat} mobile /></div>}
              {id === "mailbox" && <div className="px-4 pb-5"><MailboxPanel avatar={props.identity.avatar} /></div>}
              {id === "browser" && <BrowserTasks sessionID={props.session?.id} foregroundWork={Boolean(assistantStatus && assistantStatus.status !== "online")} />}
            </KeptPane>)}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

export function MobileWork({ session, editTask, paused }: Pick<PanelProps, "session" | "editTask"> & { paused?: boolean }) {
  return session
    ? <Tasks mobile sessionID={session.id} edit={editTask} paused={paused} />
    : <PanelCenteredEmpty title="活动" detail="暂无活动" testID="sprout-profile-activity-empty" />;
}

export function PanelEmpty({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="px-4 py-3">
      <h3 className="mb-2 text-[17px] leading-6 font-semibold">{title}</h3>
      <div className="text-[15px] leading-5 wrap-anywhere text-[#676c6c] dark:text-[#adadad]">{children}</div>
    </div>
  );
}

/**
 * Pull the assistant panel down to close it, like the iOS zoom transition. The panel follows the finger,
 * shrinking a little; past about 120 px or a quick flick it returns into the avatar, otherwise it springs
 * back. Only starts when the panel's scroll area is at the top, so ordinary scrolling is unchanged.
 */
function useProfileDragDismiss(surface: HTMLElement | null, begin: () => boolean, anchor: () => DOMRect | undefined, close: () => void) {
  const latest = useRef({ begin, anchor, close });
  latest.current = { begin, anchor, close };
  useEffect(() => {
    if (!surface) return;
    const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    let start: { id: number; x: number; y: number; t: number; scroller?: HTMLElement } | undefined;
    let dragging = false;
    let last = { y: 0, t: 0, velocity: 0 };

    function scrollerOf(target: EventTarget | null) {
      let node = target instanceof Element ? target : null;
      while (node && node !== surface) {
        if (node instanceof HTMLElement && node.scrollHeight > node.clientHeight && getComputedStyle(node).overflowY !== "visible") return node;
        node = node.parentElement;
      }
      return undefined;
    }

    function place(dy: number) {
      const pull = Math.max(0, dy);
      const scale = 1 - Math.min(0.18, pull / 1600);
      surface!.style.transformOrigin = "50% 0";
      surface!.style.transform = `translateY(${pull * 0.9}px) scale(${scale})`;
      surface!.style.borderRadius = `${Math.min(44, pull / 4)}px`;
    }

    function reset(animated: boolean) {
      if (animated && !reduce) {
        surface!.animate([{ transform: surface!.style.transform, borderRadius: surface!.style.borderRadius }, { transform: "none", borderRadius: "0px" }],
          { duration: 320, easing: "cubic-bezier(0.25, 1, 0.5, 1)" });
      }
      surface!.style.removeProperty("transform");
      surface!.style.removeProperty("border-radius");
      surface!.style.removeProperty("transform-origin");
    }

    function finish(dy: number) {
      if ((dy > 120 || (dy > 40 && last.velocity > 0.6)) && latest.current.begin()) {
        const target = latest.current.anchor();
        const frame = surface!.getBoundingClientRect();
        if (reduce || !target?.width) {
          latest.current.close();
          return;
        }
        const scale = target.width / frame.width;
        const animation = surface!.animate([
          { transform: surface!.style.transform, borderRadius: surface!.style.borderRadius, opacity: 1 },
          { transform: `translate(${target.left - frame.left}px, ${target.top - frame.top}px) scale(${scale})`, borderRadius: `${frame.width / 2}px`, opacity: 0 },
        ], { duration: 340, easing: "cubic-bezier(0.3, 0.8, 0.3, 1)", fill: "forwards" });
        surface!.style.transformOrigin = "0 0";
        void animation.finished.then(() => latest.current.close(), () => latest.current.close());
        return;
      }
      reset(true);
    }

    function down(event: PointerEvent) {
      if (!event.isPrimary || event.button !== 0 || (event.target instanceof Element && event.target.closest("input,textarea,select,[contenteditable],[role=menu]"))) return;
      start = { id: event.pointerId, x: event.clientX, y: event.clientY, t: performance.now(), scroller: scrollerOf(event.target) };
      dragging = false;
      last = { y: event.clientY, t: start.t, velocity: 0 };
    }

    function move(clientX: number, clientY: number) {
      if (!start) return false;
      const dx = clientX - start.x;
      const dy = clientY - start.y;
      if (!dragging) {
        if (Math.abs(dy) < 10 && Math.abs(dx) < 10) return false;
        if (dy <= 0 || Math.abs(dx) > dy || (start.scroller && start.scroller.scrollTop > 0)) {
          start = undefined;
          return false;
        }
        // The opening animation fills its end state; it must be done before the panel can follow the finger.
        for (const animation of surface!.getAnimations()) {
          if (animation.playState !== "finished") {
            start = undefined;
            return false;
          }
          animation.cancel();
        }
        dragging = true;
      }
      const now = performance.now();
      last = { y: clientY, t: now, velocity: now > last.t ? (clientY - last.y) / (now - last.t) : last.velocity };
      place(dy);
      return true;
    }

    function pointerMove(event: PointerEvent) {
      if (start?.id !== event.pointerId || event.pointerType === "touch") return;
      if (move(event.clientX, event.clientY)) event.preventDefault();
    }

    function touchMove(event: TouchEvent) {
      if (!start || event.touches.length !== 1) return;
      const touch = event.touches[0];
      if (move(touch.clientX, touch.clientY) && event.cancelable) event.preventDefault();
    }

    function up(event: PointerEvent) {
      if (start?.id !== event.pointerId) return;
      // Touch scrolling can cancel pointer events before touchend; the touch handler owns completion.
      if (event.type === "pointercancel" && event.pointerType === "touch") return;
      const dy = event.clientY - start.y;
      const was = dragging;
      start = undefined;
      dragging = false;
      if (!was) return;
      if (event.type === "pointercancel" && event.pointerType !== "touch") reset(true);
      else finish(dy);
    }

    function touchEnd(event: TouchEvent) {
      if (!dragging || event.touches.length) return;
      const touch = event.changedTouches[0];
      const dy = touch ? touch.clientY - (start?.y ?? touch.clientY) : 0;
      start = undefined;
      dragging = false;
      if (event.type === "touchcancel") reset(true);
      else finish(dy);
    }

    surface.addEventListener("pointerdown", down);
    surface.addEventListener("pointermove", pointerMove);
    surface.addEventListener("pointerup", up);
    surface.addEventListener("pointercancel", up);
    surface.addEventListener("touchmove", touchMove, { passive: false });
    surface.addEventListener("touchend", touchEnd);
    surface.addEventListener("touchcancel", touchEnd);
    return () => {
      surface.removeEventListener("pointerdown", down);
      surface.removeEventListener("pointermove", pointerMove);
      surface.removeEventListener("pointerup", up);
      surface.removeEventListener("pointercancel", up);
      surface.removeEventListener("touchmove", touchMove);
      surface.removeEventListener("touchend", touchEnd);
      surface.removeEventListener("touchcancel", touchEnd);
    };
  }, [surface]);
}
