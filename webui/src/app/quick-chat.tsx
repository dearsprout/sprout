import { X } from "@/components/ui/icons";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { MouseEvent as ReactMouseEvent, ReactNode } from "react";
import type { AssistantStatus, Identity } from "@/client/api";
import { AssistantActivity } from "@/features/identity/assistant-activity";
import { Button } from "@/components/ui/button";
import { AvatarPortrait } from "@/features/identity/portrait";
import { useShowsAvatar } from "@/lib/browser-theme";
import { cn } from "@/lib/utils";
import { postNative, useNativeCommands } from "@/lib/native-shell";

const hintKey = "sprout.quickChat.hintSeen.v1";

/** What keeps a press for itself; the rest of the composer card and the top of the panel move the window. */
const pressable = "button, a, input, textarea, select, summary, [role=button], [role=menu], [role=dialog], [contenteditable=true]";
/** Menus, pickers and dialogs may reach past the card. */
const overlays = "[data-radix-popper-content-wrapper], [role=menu], [role=dialog], [role=alertdialog]";

const grow = "motion-safe:duration-[270ms] motion-safe:ease-[cubic-bezier(.32,.72,0,1)]";

/**
 * The Mac client's quick chat (`?surface=quick`). The window is a clear 520 × 680; clicks beside
 * the drawn part reach what is behind it. Collapsed there is only the chat's composer, a 416 pt card with the assistant on
 * its top edge. The first message grows a 440 × 576 chat around the composer, which stays where it is. 展开 returns to the
 * main window, × or Esc puts the panel away, and every new show starts collapsed.
 */
export function QuickChatSurface({ identity, status, notice, chat }: {
  identity: Identity;
  status?: AssistantStatus;
  notice?: string;
  chat: (sent: () => void) => ReactNode;
}) {
  const [expanded, setExpanded] = useState(false);
  const [still, setStill] = useState(false);
  const [hint, setHint] = useState(() => readHint());
  const [composerHeight, setComposerHeight] = useState(100);
  const root = useRef<HTMLDivElement>(null);
  const card = useRef<HTMLDivElement>(null);
  const portrait = useRef<HTMLDivElement>(null);
  const showsAvatar = useShowsAvatar();

  useEffect(() => { focusField(); }, []);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.isComposing || event.defaultPrevented || document.querySelector(overlays)) return;
      event.preventDefault();
      postNative({ type: "dismiss" });
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  // The shell sends focusComposer when it shows the panel and once it has put it away.
  useNativeCommands((command) => {
    if (command !== "focusComposer") return;
    setStill(true);
    setExpanded(false);
    requestAnimationFrame(focusField);
  });

  function sent() {
    if (hint) { setHint(false); writeHint(); }
    setStill(false);
    setExpanded(true);
  }

  // The composer grows upwards with its text and attachments, and the assistant rides on it.
  useLayoutEffect(() => {
    const form = root.current?.querySelector<HTMLElement>("[data-testid=sprout-composer]");
    if (!form) return;
    const measure = () => setComposerHeight(form.offsetHeight);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(form);
    return () => observer.disconnect();
  });

  useEffect(() => {
    let last = "";
    const report = () => {
      let solid = [0, 0, window.innerWidth, window.innerHeight] as [number, number, number, number];
      if (!document.querySelector(overlays) && card.current) {
        const { left, right, bottom, height } = card.current.getBoundingClientRect();
        const inset = expanded ? 0 : 12;
        const top = bottom - (expanded ? height : composerHeight + inset) - (showsAvatar ? expanded ? 32 : 36 : 0);
        solid = [left + inset, top, right - left - 2 * inset, bottom - inset - top].map(Math.round) as typeof solid;
      }
      const key = solid.join();
      if (key === last) return;
      last = key;
      postNative({ type: "quickChat", solid });
    };
    report();
    const observer = new MutationObserver(report);
    observer.observe(document.body, { childList: true });
    window.addEventListener("resize", report);
    return () => { observer.disconnect(); window.removeEventListener("resize", report); };
  }, [expanded, composerHeight, showsAvatar]);

  function press(event: ReactMouseEvent) {
    if (event.button !== 0 || !(event.target instanceof Element) || event.target.closest(pressable) || !card.current) return;
    const onTop = expanded && event.clientY < card.current.getBoundingClientRect().top + 56;
    if (!onTop && !event.target.closest("[data-testid=sprout-composer]") && !portrait.current?.contains(event.target)) return;
    // The field keeps its caret and nothing gets selected while the window moves.
    event.preventDefault();
    postNative({ type: "dragWindow" });
  }

  const label = notice || (hint && !expanded ? "按 Esc 键忽略" : "");
  const top = expanded ? "calc(100dvh - 104px)" : `${composerHeight + 12}px`;
  const motion = still ? "" : `motion-safe:transition-[height,bottom,width,opacity] ${grow}`;
  return (
    <div ref={root} data-testid="quick-chat" data-expanded={expanded || undefined} onMouseDown={press} className="fixed inset-0 overflow-hidden">
      <div aria-hidden="true" style={{ height: top }} className={cn("absolute inset-x-10 bottom-10 rounded-[28px] bg-[#fcfcfc] shadow-[0_6px_16px_#11111229,0_8px_32px_#1111121f] dark:bg-[#171717]", motion, !expanded && "opacity-0")} />
      <div ref={card} className={cn("absolute inset-x-10 bottom-10 flex h-[calc(100dvh-104px)]", expanded ? "overflow-hidden rounded-[28px]"
        : "pointer-events-none [&_[data-composer-dock]]:pointer-events-auto [&_[data-testid=chat-jump-to-latest]]:hidden [&_main]:overflow-visible [&_main>:not(section)]:invisible [&_section>:not([data-composer-dock])]:invisible")}>
        {chat(sent)}
      </div>
      {expanded && <>
        <QuickButton label="关闭快速聊天" className="start-[52px]" onClick={() => postNative({ type: "dismiss" })}><X aria-hidden="true" className="size-[15px]!" strokeWidth={2} /></QuickButton>
        <QuickButton label="展开快速聊天" className="end-[52px]" onClick={() => postNative({ type: "openMain" })}><ExpandIcon /></QuickButton>
      </>}
      <div ref={portrait} data-portrait="" style={{ bottom: `calc(${top} + ${expanded ? 8 : 28}px)` }} className={cn("absolute start-1/2 z-40 -translate-x-1/2 rtl:translate-x-1/2", motion)}>
        {showsAvatar && <div className={cn("overflow-hidden rounded-full bg-white shadow-[0_2px_10px_#1111122e] dark:bg-[#2a2a2c]", motion, expanded ? "size-16" : "size-12")}>
          <AvatarPortrait avatar={identity.avatar} status={status?.status} workKind={status?.workKind} className="size-full" />
        </div>}
        {expanded && status && status.status !== "online" && <span className={cn("absolute start-1/2 w-max max-w-[220px] -translate-x-1/2 truncate rounded-full bg-white/95 px-3 py-1 text-[12px] leading-4 text-[#00040996] shadow-[0_1px_6px_#1111121f] dark:bg-[#282828] dark:text-[#adadad]", showsAvatar ? "top-14" : "top-0")}>
          <AssistantActivity snapshot={status} />
        </span>}
        {label && <p role={notice ? "status" : undefined} className="absolute start-1/2 bottom-full mb-3 w-max max-w-[416px] -translate-x-1/2 truncate text-[12px] leading-4 font-semibold text-white [text-shadow:0_1px_3px_#000000a6]">{label}</p>}
      </div>
    </div>
  );
}

/** A window with an arrow head in two opposite corners. */
function ExpandIcon() {
  return <svg viewBox="0 0 20 20" aria-hidden="true" className="size-5! fill-none stroke-current" strokeWidth={1.5} strokeLinecap="round" strokeLinejoin="round">
    <rect x="2.5" y="3.5" width="15" height="13" rx="3.4" /><path d="M11.4 6.8h2.8v2.8M8.6 13.2H5.8v-2.8" />
  </svg>;
}

function QuickButton({ label, onClick, className, children }: { label: string; onClick: () => void; className: string; children: ReactNode }) {
  return (
    <Button type="button" variant="quiet" size="icon" aria-label={label} title={label} onClick={onClick}
      className={cn("absolute top-[75px] z-30 size-8 rounded-full bg-white text-[#111112] shadow-[0_1px_10px_#1111121a] hover:bg-[#f4f5f6] dark:bg-[#2a2a2c] dark:text-[#f2f2f4] dark:hover:bg-[#363638]", className)}>
      {children}
    </Button>
  );
}

function focusField() {
  document.getElementById("message-draft")?.focus({ preventScroll: true });
}

function readHint() {
  try { return localStorage.getItem(hintKey) !== "1"; } catch { return true; }
}

function writeHint() {
  try { localStorage.setItem(hintKey, "1"); } catch { /* the hint shows again next time */ }
}
