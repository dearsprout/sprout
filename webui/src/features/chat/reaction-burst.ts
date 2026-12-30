import { useLayoutEffect, useRef } from "react";

/**
 * The assistant's new reaction where it lands (iOS `ReactionBurst`): the emoji drops into its badge, and as it
 * settles a few dots in its own colour fly a finger's width and fade, with a short vibration where the browser can.
 * Only a reaction that arrives live is announced; history and scrolling stay still. Reduced motion stays still too.
 */
const expected = new Map<string, number>();
const landing = 140, side = 120;

export function expectReactionBurst(messageID: string) {
  const now = performance.now();
  // A badge off screen misses its moment instead of bursting when scrolled to.
  for (const [id, until] of expected) if (until <= now) expected.delete(id);
  expected.set(messageID, now + 2000);
}

/** The badge's element; its first child is the emoji that drops in. */
export function useReactionBurst<T extends HTMLElement>(messageID: string, emoji: string | undefined) {
  const badge = useRef<T>(null);
  useLayoutEffect(() => {
    const until = emoji ? expected.get(messageID) : undefined;
    if (!emoji || until === undefined) return;
    expected.delete(messageID);
    const element = badge.current;
    if (until <= performance.now() || document.visibilityState !== "visible" || !element) return;
    const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (!reduce) element.firstElementChild?.animate([
      { transform: "translateY(-15px)", easing: "cubic-bezier(0.5, 0, 0.9, 0.6)" },
      { transform: "translateY(2.5px)", offset: 0.42, easing: "ease-in-out" },
      { transform: "translateY(-0.8px)", offset: 0.72, easing: "ease-in-out" },
      { transform: "none" },
    ], { duration: 340 });
    setTimeout(() => {
      const box = element.getBoundingClientRect();
      const x = box.left + box.width / 2, y = box.top + box.height / 2;
      if (!box.width || x < 0 || x > innerWidth || y < 0 || y > innerHeight) return;
      // Browsers without vibration, or before the first tap on the page, ignore it.
      navigator.vibrate?.(18);
      if (!reduce) throwDots(x, y, emojiColor(emoji));
    }, landing);
  }, [messageID, emoji]);
  return badge;
}

function throwDots(x: number, y: number, color: string) {
  const canvas = document.createElement("canvas");
  const context = canvas.getContext("2d");
  if (!context) return;
  const scale = Math.min(devicePixelRatio || 1, 3);
  canvas.width = canvas.height = side * scale;
  canvas.setAttribute("aria-hidden", "true");
  canvas.dataset.testid = "reaction-burst";
  canvas.style.cssText = `position:fixed;left:${x - side / 2}px;top:${y - side / 2}px;width:${side}px;height:${side}px;z-index:60;pointer-events:none`;
  document.body.append(canvas);
  const count = 7, duration = 620;
  const dots = Array.from({ length: count }, (_, index) => ({
    angle: -Math.PI / 2 + (index + (Math.random() - 0.5) * 0.4) * 2 * Math.PI / count,
    reach: 26 + Math.random() * 14, delay: Math.random() * 50,
  }));
  const start = performance.now();
  context.fillStyle = color;
  const frame = (now: number) => {
    context.setTransform(scale, 0, 0, scale, 0, 0);
    context.clearRect(0, 0, side, side);
    let alive = false;
    for (const dot of dots) {
      const t = (now - start - dot.delay) / duration;
      if (t >= 1) continue;
      alive = true;
      if (t < 0) continue;
      const out = 1 - (1 - t) ** 3;
      context.globalAlpha = Math.min(1, (1 - t) / 0.55);
      context.beginPath();
      context.arc(side / 2 + Math.cos(dot.angle) * dot.reach * out, side / 2 + Math.sin(dot.angle) * dot.reach * out + 9 * t * t, 1.6, 0, Math.PI * 2);
      context.fill();
    }
    if (alive) requestAnimationFrame(frame); else canvas.remove();
  };
  requestAnimationFrame(frame);
}

/** The emoji's own colour: its pixels averaged, the more colourful ones counting more, a little deeper. */
function emojiColor(emoji: string) {
  const size = 24;
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = size;
  const context = canvas.getContext("2d", { willReadFrequently: true });
  if (!context) return "#8a8a8e";
  context.font = "19px sans-serif";
  context.textBaseline = "top";
  context.fillText(emoji, 0, 2);
  const { data } = context.getImageData(0, 0, size, size);
  let red = 0, green = 0, blue = 0, total = 0;
  for (let index = 0; index < data.length; index += 4) {
    const [r = 0, g = 0, b = 0, alpha = 0] = data.subarray(index, index + 4);
    if (alpha <= 200) continue;
    const weight = (Math.max(r, g, b) - Math.min(r, g, b)) ** 2 + 1;
    red += r * weight; green += g * weight; blue += b * weight; total += weight;
  }
  if (!total) return "#8a8a8e";
  const shade = (sum: number) => Math.round(sum / total * 0.92);
  return `rgb(${shade(red)} ${shade(green)} ${shade(blue)})`;
}
