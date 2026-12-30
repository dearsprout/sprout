import { useLayoutEffect, useRef } from "react";
import { LoaderCircle } from "lucide-react";
import { AlertCircle, Plug, ZapOff } from "@/components/ui/icons";
import { Button } from "@/components/ui/button";
import { useHandover } from "@/components/ui/use-handover";
import { cn } from "@/lib/utils";
import type { ConnectionPhase } from "@/features/connection/use-connection-recovery";

/** Under the assistant's name; `panel` is the line of the assistant's own page, with the red struck-out bolt when offline. */
/** `retry` adds a button where there is no avatar to press for another try. */
export function ConnectionLabel({ phase, panel = false, retry }: { phase: ConnectionPhase; panel?: boolean; retry?: () => void }) {
  const label = <p data-testid="sprout-reconnect-state" role="status"
    className={panel ? "mt-1 flex items-center justify-center gap-1.5 text-[17px] leading-6" : "mt-1 text-center text-xs font-medium text-muted-foreground"}>
    {panel && phase === "disconnected" && <ZapOff aria-hidden="true" className="size-[18px] text-[#d70015] dark:text-[#ff5a66]" strokeWidth={1.8} />}
    {phase === "reconnecting" ? "正在连接" : "已断开连接"}
  </p>;
  return retry ? <div className="flex flex-wrap items-center justify-center gap-x-3">{label}
    <button type="button" aria-label="重试连接" onClick={retry} className="mt-1 text-[15px] leading-6 font-medium text-[#0264d4] dark:text-[#1493ff]">重试</button>
  </div> : label;
}

/**
 * The load error for a page with nothing to show (recorded offline on the iPhone, 2026-12-05): centred text and
 * a black capsule 重试. The feed has a title and a 73 x 43 pt button; the ideas page one line and 62 x 35 pt.
 * Same as iOS `PageLoadError`.
 */
export function PageLoadError({ title, message, prominent = false, retry, testID }: {
  title?: string; message: string; prominent?: boolean; retry: () => void; testID?: string;
}) {
  return <div role="status" data-testid={testID} className={cn("flex flex-col items-center text-center", prominent ? "gap-[18px]" : "gap-4")}>
    <div className="flex flex-col items-center gap-3">
      {title && <p className="text-[20px] leading-[25px] font-semibold">{title}</p>}
      <p className={cn("text-[15px] leading-5", title ? "text-[#676c6c] dark:text-[#adadad]" : "")}>{message}</p>
    </div>
    <button type="button" onClick={retry}
      className={cn("rounded-full bg-[#101010] font-semibold text-white dark:bg-[#f4f4f4] dark:text-[#101010]",
        prominent ? "h-[43px] px-[18px] text-[17px]" : "h-[35px] px-4 text-[15px]")}>重试</button>
  </div>;
}

export function Failure({ message }: { message: string }) {
  return (
    <p role="alert" className="flex items-start gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-900 dark:border-rose-700/50 dark:bg-rose-950/60 dark:text-rose-200">
      <AlertCircle aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <span className="min-w-0 wrap-anywhere">{message}</span>
    </p>
  );
}

/**
 * The loading ring, with a line of text under it when there is something to say (iOS `ProgressView`). It is centred in
 * the room it gets: a block of its own height, or with `page` everything from here to the end of the page or dialog.
 * `inline` is a line within content that stays, such as the next page of a list.
 */
export function Loading({ label, page = false, inline = false, className }: {
  label?: string; page?: boolean; inline?: boolean; className?: string;
} = {}) {
  const element = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (page && element.current) fillPage(element.current);
  }, [page]);
  useHandover(element);
  return (
    <div ref={element} role="status" aria-label={label ?? "正在加载"} data-placeholder=""
      className={cn("sprout-late flex items-center justify-center gap-2 text-stone-600 dark:text-[#adadad]",
        inline ? "text-sm" : "min-h-24 w-full flex-col text-[15px]", className)}>
      <LoaderCircle aria-hidden="true" className={cn("motion-safe:animate-spin", inline ? "size-4" : "size-6")} />
      {label}
    </div>
  );
}

/** Grows the ring's block to the end of its scroll area or dialog, less whatever follows it there. */
function fillPage(element: HTMLElement) {
  let area = element.parentElement;
  while (area && area !== document.body && area.getAttribute("role") !== "dialog"
    && !["auto", "scroll"].includes(getComputedStyle(area).overflowY)) area = area.parentElement;
  if (!area) return;
  const least = element.offsetHeight;
  const bottom = Math.min(area.getBoundingClientRect().bottom, window.innerHeight);
  const room = bottom - element.getBoundingClientRect().top;
  if (room <= least) return;
  element.style.minHeight = `${room}px`;
  const excess = area.scrollHeight - area.clientHeight;
  if (excess > 0) element.style.minHeight = `${Math.max(least, room - excess)}px`;
}

export function ConnectionFeedback({ error, reconnect, configure }: {
  error: string;
  reconnect: () => void;
  configure: () => void;
}) {
  if (!error) return <Loading label="正在读取对话" />;
  return (
    <>
      <Failure message={error} />
      <div className="flex w-full max-w-[440px] flex-col gap-2">
        <Button type="button" variant="glass" className="min-h-12 w-full rounded-full" onClick={reconnect}>重新连接</Button>
        <Button type="button" variant="glass" className="min-h-12 w-full rounded-full" onClick={configure}>
          <Plug aria-hidden="true" data-icon="inline-start" />连接 Sprout 服务
        </Button>
      </div>
    </>
  );
}
