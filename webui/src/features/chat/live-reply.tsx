import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";
import { MessageMarkdown } from "./message-markdown";
import { advanceReveal, expansionMs, freshSegments, pruneReveals, revealEnd } from "./stream-reveal";
import type { Reveal } from "./stream-reveal";

type Progress = { progress: number; reveals: Reveal[]; expansionStart?: number };

// Kept per live row, so a row the virtual list unmounts and mounts again does not type its text a second time.
const memory = new Map<string, Progress>();

/** A row that showed its reply coming in; its stored message finishes what the streamed text began. */
export const hasReveal = (key: string) => memory.has(key);

function settled(length: number): Progress {
  return { expansionStart: undefined, progress: length, reveals: [{ length, time: Number.NEGATIVE_INFINITY }] };
}

/**
 * The part of a streaming reply to show now, and the stretches still fading in. Text arriving in bursts is let
 * out frame by frame at a pace that keeps up with the stream; reduced motion shows everything at once.
 */
export function useRevealedText(key: string, target: string) {
  const record = useMemo(() => {
    let value = memory.get(key);
    if (!value) {
      value = { progress: 0, reveals: [{ length: 0, time: Number.NEGATIVE_INFINITY }] };
      memory.set(key, value);
      if (memory.size > 24) memory.delete(memory.keys().next().value as string);
    }
    return value;
  }, [key]);
  const [, setFrame] = useState(0);
  // A reset stream starts over shorter: show what is there.
  if (record.progress > target.length) Object.assign(record, settled(target.length));

  useEffect(() => {
    if (record.progress >= target.length) return;
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      Object.assign(record, settled(target.length));
      setFrame((frame) => frame + 1);
      return;
    }
    let frame = 0;
    let last = performance.now();
    const tick = (now: number) => {
      record.progress = advanceReveal(record.progress, target.length, now - last);
      last = now;
      const length = revealEnd(target, record.progress);
      if (length > record.reveals[record.reveals.length - 1].length) {
        record.reveals = pruneReveals([...record.reveals, { length, time: now }], now);
        setFrame((value) => value + 1);
      }
      if (record.progress < target.length) frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
  }, [record, target]);

  const length = revealEnd(target, record.progress);
  return { text: target.slice(0, length), fresh: freshSegments(record.reveals, performance.now()) };
}

/**
 * A reply still coming in: typing dots until its first words, then its text let out smoothly, each new stretch fading
 * in. The dots take the height of one line, so the first words change nothing around them.
 */
type ReplyProps = { rowKey: string } & Omit<ComponentProps<typeof MessageMarkdown>, "fresh">;

export function LiveReplyText(props: ReplyProps) {
  const duration = expansionMs(props.text);
  return duration ? <ExpandingReply {...props} duration={duration} /> : <TypingReply {...props} />;
}

// The grid interpolates to the intrinsic height even if fonts or lazy Markdown load mid-animation.
function ExpandingReply({ rowKey, duration, ...body }: ReplyProps & { duration: number }) {
  const viewport = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const record = memory.get(rowKey);
    if (!record || record.progress >= body.text.length) return;
    const box = viewport.current!;
    const finish = () => Object.assign(record, settled(body.text.length));
    const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
    const now = performance.now();
    const elapsed = now - (record.expansionStart ??= now);
    if (motion.matches || elapsed >= duration || !box.animate) {
      finish();
      return;
    }
    const mask = {
      maskImage: "linear-gradient(black calc(100% - 32px), transparent)",
      maskSize: "100% calc(100% + 32px)",
    };
    const animation = box.animate([
      { ...mask, gridTemplateRows: "0fr", maskPosition: "0 100%" },
      { offset: 0.9, maskPosition: "0 100%" },
      { ...mask, gridTemplateRows: "1fr", maskPosition: "0 0%" },
    ], { duration, delay: -elapsed, easing: "cubic-bezier(.333,0,.667,1)" });
    animation.onfinish = finish;
    const stop = () => animation.finish();
    motion.addEventListener("change", stop);
    return () => {
      motion.removeEventListener("change", stop);
      animation.onfinish = null;
      animation.cancel();
    };
  }, [rowKey, body.text.length, duration]);
  return <div ref={viewport} className="grid min-h-[1lh] min-w-0 grid-cols-1">
    <div className="min-h-0 overflow-clip"><MessageMarkdown {...body} /></div>
  </div>;
}

function TypingReply({ rowKey, text, ...rest }: ReplyProps) {
  const shown = useRevealedText(rowKey, text);
  const waiting = !shown.text.trim();
  const viewport = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  // Only the inner box has a natural height. The virtual list measures the
  // outer box as it grows, including when another line arrives mid-transition.
  useLayoutEffect(() => {
    const box = viewport.current!;
    const body = content.current!;
    const observer = new ResizeObserver(([entry]) => {
      box.style.height = entry.contentRect.height + "px";
    });
    observer.observe(body);
    return () => observer.disconnect();
  }, [rowKey]);
  return <div ref={viewport} className={cn("relative min-h-[1lh] overflow-clip motion-safe:transition-[height] motion-safe:duration-[240ms] motion-safe:ease-[cubic-bezier(.333,0,.667,1)]", shown.text.length < text.length || waiting ? "min-w-[33px]" : "min-w-0")}>
    <div ref={content} className="flow-root min-h-[1lh]">
      <MessageMarkdown {...rest} text={shown.text} fresh={shown.fresh} />
    </div>
    <span aria-hidden="true" className={cn("pointer-events-none absolute start-0 top-0 flex h-[1lh] items-center gap-1.5 motion-safe:transition-opacity motion-safe:duration-150", !waiting && "opacity-0")}>
      {[0, 120, 240].map((delay) => (
        <span key={delay} data-slot="reply-wave-dot"
          className={cn("size-[7px] rounded-full bg-[#747474] opacity-94 dark:bg-[#adadad]", waiting && "motion-safe:animate-[sprout-reply-wave_1620ms_ease-in-out_infinite]")}
          style={{ animationDelay: `${delay}ms` }} />
      ))}
    </span>
    {waiting && <span role="status" className="sr-only">正在等待助理回复</span>}
  </div>;
}
