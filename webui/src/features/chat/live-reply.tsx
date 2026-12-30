import { useEffect, useMemo, useState } from "react";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";
import { MessageMarkdown } from "./message-markdown";
import { advanceReveal, freshSegments, pruneReveals, revealEnd } from "./stream-reveal";
import type { Reveal } from "./stream-reveal";

type Progress = { progress: number; target: number; reveals: Reveal[] };

// Kept per live row, so a row the virtual list unmounts and mounts again does not type its text a second time.
const memory = new Map<string, Progress>();

/** A row that showed its reply coming in; its stored message finishes what the streamed text began. */
export const hasReveal = (key: string) => memory.has(key);

/** Text of this row is still being let out. */
export function isRevealing(key: string) {
  const record = memory.get(key);
  return Boolean(record && record.progress < record.target);
}

function settled(length: number): Progress {
  return { progress: length, target: length, reveals: [{ length, time: Number.NEGATIVE_INFINITY }] };
}

/**
 * The part of a streaming reply to show now, and the stretches still fading in. Text arriving in bursts is let
 * out frame by frame at a pace that keeps up with the stream; reduced motion shows everything at once.
 */
export function useRevealedText(key: string, target: string) {
  const record = useMemo(() => {
    let value = memory.get(key);
    if (!value) {
      value = { progress: 0, target: 0, reveals: [{ length: 0, time: Number.NEGATIVE_INFINITY }] };
      memory.set(key, value);
      if (memory.size > 24) memory.delete(memory.keys().next().value as string);
    }
    return value;
  }, [key]);
  const [, setFrame] = useState(0);
  record.target = target.length;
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
export function LiveReplyText({ rowKey, text, ...rest }: { rowKey: string } & Omit<ComponentProps<typeof MessageMarkdown>, "fresh">) {
  const shown = useRevealedText(rowKey, text);
  const waiting = !shown.text.trim();
  return <div className={cn("relative min-h-[1lh]", shown.text.length < text.length || waiting ? "min-w-[33px]" : "min-w-0")}>
    <MessageMarkdown {...rest} text={shown.text} fresh={shown.fresh} />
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
