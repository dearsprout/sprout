/**
 * Smooth streaming for a reply that arrives in bursts: the shown text catches up with what has arrived at an
 * even, adaptive pace, and each newly shown stretch fades in. Pure functions, shared by the live reply and tests.
 */

/** A point on the reveal: `length` characters were on screen at `time` (ms, performance clock). */
export type Reveal = { length: number; time: number };
/** A stretch of the text that is still fading in; `delay` is negative, the time it has already been visible. */
export type FreshSegment = { from: number; to: number; delay: number };

/** How long a newly shown stretch takes to fade in. */
export const revealFadeMs = 320;
/** Whatever has arrived is shown within about this long, so the next burst usually lands before the text runs out. */
const catchUpSeconds = 0.32;
/** Never slower than this, so a short tail still reads as typing rather than crawling. */
const minimumRate = 40;

/** The next reveal position (fractional characters) after `elapsedMs` of animation toward `target` characters. */
export function advanceReveal(progress: number, target: number, elapsedMs: number): number {
  if (progress >= target) return target;
  const backlog = target - progress;
  const rate = Math.max(minimumRate, backlog / catchUpSeconds);
  return Math.min(target, progress + rate * Math.max(0, elapsedMs) / 1000);
}

/** The whole-character end for a fractional position, never inside a surrogate pair. */
export function revealEnd(text: string, progress: number): number {
  let end = Math.max(0, Math.min(text.length, Math.floor(progress)));
  if (end > 0 && end < text.length) {
    const previous = text.charCodeAt(end - 1);
    if (previous >= 0xd800 && previous <= 0xdbff) end += 1;
  }
  return end;
}

/** Drops reveal points that finished fading long ago, keeping the last settled one as the start of the next stretch. */
export function pruneReveals(reveals: Reveal[], now: number): Reveal[] {
  let first = 0;
  while (first + 1 < reveals.length && now - reveals[first + 1].time >= revealFadeMs) first += 1;
  return first ? reveals.slice(first) : reveals;
}

/** The stretches still fading in at `now`, as character ranges of the shown text. */
export function freshSegments(reveals: readonly Reveal[], now: number): FreshSegment[] {
  const segments: FreshSegment[] = [];
  for (let index = 1; index < reveals.length; index++) {
    const age = now - reveals[index].time;
    const from = reveals[index - 1].length;
    const to = reveals[index].length;
    if (age < revealFadeMs && to > from) segments.push({ from, to, delay: -Math.max(0, age) });
  }
  return segments;
}

const joiner = "​";
const fence = /^\s{0,3}(```|~~~)/;

/**
 * Chat Markdown keeps the author's line breaks (a single newline is a line break in a chat reply, not an app),
 * except inside fenced code. `**` gets zero-width neighbours so pairs next to Chinese punctuation still close,
 * as on iOS (`MessageText`). `offset(i)` is where character `i` of the original text sits in the prepared text.
 */
export function prepareChatMarkdownMapped(text: string): { text: string; offset: (index: number) => number } {
  const lines = text.split("\n");
  const map = new Int32Array(text.length + 1);
  let fenced = false;
  let out = "";
  let raw = 0;
  lines.forEach((line, index) => {
    if (fence.test(line)) fenced = !fenced;
    const plain = fenced || fence.test(line);
    for (let at = 0; at < line.length; at++) {
      if (!plain && line.startsWith("**", at)) {
        map[raw] = out.length + joiner.length;
        map[raw + 1] = out.length + joiner.length + 1;
        out += `${joiner}**${joiner}`;
        raw += 2;
        at += 1;
      } else {
        map[raw] = out.length;
        out += line[at];
        raw += 1;
      }
    }
    const next = lines[index + 1];
    if (!plain && line.trim() && next?.trim() && !fence.test(next)) out += "  ";
    if (index < lines.length - 1) {
      map[raw] = out.length;
      out += "\n";
      raw += 1;
    }
  });
  map[raw] = out.length;
  return { text: out, offset: (index) => map[Math.max(0, Math.min(text.length, index))] };
}

/** Long replies use a single layout. Keep in sync with StreamHeight in iOS. */
export function expansionMs(text: string) {
  if (text.length < 240 && text.split("\n", 10).length < 10) return 0;
  return Math.min(2200, 480 + 26 * Math.sqrt(text.length));
}
