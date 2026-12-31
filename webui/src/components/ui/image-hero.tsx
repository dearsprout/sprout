import { ArrowDownToLine } from "@/components/ui/icons";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { PointerEvent as ReactPointerEvent, ReactNode } from "react";
import { createPortal, flushSync } from "react-dom";
import { DropdownMenu } from "radix-ui";
import { Button } from "@/components/ui/button";
import { glassSurface } from "@/components/ui/glass";
import { Glyph } from "@/components/ui/glyph";
import { pressMenuDestructive, pressMenuPanel, pressMenuRow } from "@/components/ui/press-menu";
import { canvasColor, useCanvasCover } from "@/lib/canvas";
import { cn } from "@/lib/utils";

/**
 * A picture lifted out of its card (iOS `ImageHero` with `ImageHeroStyle.lifted`): it grows out of the card in 0.3 s
 * while the page dips about 28% darker and clears again, and rests centred within 16 px side margins (a tall one
 * stays 63 px below the safe-area top and 50 px above its bottom) with 10 px corners. A tap fills the screen over
 * black with square corners and no close button; another tap goes back. Pinch zooms up to 4×; a vertical drag or
 * the close button shrinks it back into the card. Feed cards have 14 px corners, library media 15 px.
 *
 * With a `stage` (the pictures and videos of a conversation) it lies on black, inside the app its own `chrome` leaves
 * free. A sideways drag then brings in the `neighbours`; once one has taken the middle, `onPage` hands over its `src`.
 */
export function ImageHero({ src, thumbnail, label = "图片", source, sourceCorner, actions, stage, chrome: bars, media, size, neighbours, onPage, centreTap, overlay, tap, locked = false, escape, onClosed }: {
  src: string;
  /** A copy already on screen (the card's picture) that flies while `src` loads. */
  thumbnail?: string;
  label?: string;
  source?: HTMLElement | null;
  sourceCorner: number;
  /** Library pictures: a save button and a … menu at the top right (iOS `ArtifactScreen`). Feed pictures have none. */
  actions?: { copy?: () => void; share: () => void; download: () => void; remove: () => void };
  /** Pixels kept free above, below and beside the resting picture. */
  stage?: { top: number; bottom: number; side: number };
  /** Replaces the close button and the actions; it fades with them. */
  chrome?: (close: () => void) => ReactNode;
  /** Plays over the picture, which then is its poster. */
  media?: ReactNode;
  /** The true size, where `src` does not tell it. */
  size?: { width: number; height: number };
  /** Pictures before and after this one. */
  neighbours?: { previous?: string; next?: string };
  onPage?: (step: -1 | 1) => void;
  /** Takes the taps on the middle of a picture that does not fill the screen. */
  centreTap?: () => void;
  /** Lies on the picture, moves with it and fades with the chrome. */
  overlay?: ReactNode;
  /** Replaces what a tap does; the point is given as shares of the picture, when it was hit. */
  tap?: (point?: { x: number; y: number }) => void;
  /** Leaves out the drag that closes. */
  locked?: boolean;
  /** Replaces what Escape does. */
  escape?: () => void;
  onClosed: () => void;
}) {
  const corner = stage ? 18 : 10;
  const ground = () => stage ? "#000000" : canvasColor();
  const root = useRef<HTMLDivElement>(null);
  const backdrop = useRef<HTMLDivElement>(null);
  const shade = useRef<HTMLDivElement>(null);
  const picture = useRef<HTMLDivElement>(null);
  const closeButton = useRef<HTMLButtonElement>(null);
  const previous = useRef<HTMLImageElement>(null);
  const next = useRef<HTMLImageElement>(null);
  const [shown, setShown] = useState(src === thumbnail || !thumbnail ? src : thumbnail);
  const [chrome, setChrome] = useState(false);
  const state = useRef({
    size: { width: 0, height: 0 }, ready: false, filled: false, closing: false, moving: false,
    zoom: { scale: 1, x: 0, y: 0 },
  });
  const latestClosed = useRef(onClosed);
  latestClosed.current = onClosed;
  const reduce = typeof window !== "undefined" && window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
  const duration = reduce ? 200 : 300;
  const easing = "cubic-bezier(0.25, 1, 0.4, 1)";
  const [filled, setFilled] = useState(false);
  const [leaving, setLeaving] = useState(false);
  useCanvasCover(filled || stage && !leaving ? "#000000" : undefined);

  /** Where the unzoomed picture rests: the whole screen once filled, else inside the margins, centred. */
  function resting(filled = state.current.filled, size = state.current.size) {
    const view = root.current!;
    const width = view.clientWidth, height = view.clientHeight;
    const safe = safeArea(view);
    const area = filled ? { x: 0, y: 0, width, height }
      : stage ? { x: stage.side, y: stage.top, width: width - stage.side * 2, height: Math.max(60, height - stage.top - stage.bottom) }
      : { x: safe.left + 16, y: safe.top + 63, width: width - safe.left - safe.right - 32, height: height - safe.top - safe.bottom - 113 };
    const { width: w, height: h } = size;
    let scale = Math.min(area.width / Math.max(w, 1), area.height / Math.max(h, 1));
    // A wide screen shows a small picture at its own size rather than blowing it up.
    if (!filled && width > 640) scale = Math.min(scale, 1);
    const fit = { width: w * scale, height: h * scale };
    return {
      x: clamp((width - fit.width) / 2, area.x, area.x + area.width - fit.width),
      y: clamp((height - fit.height) / 2, area.y, area.y + area.height - fit.height),
      ...fit, corner: filled ? 0 : corner,
    };
  }

  function place(frame: Frame) {
    const element = picture.current!;
    element.style.left = `${frame.x}px`;
    element.style.top = `${frame.y}px`;
    element.style.width = `${frame.width}px`;
    element.style.height = `${frame.height}px`;
    element.style.borderRadius = `${frame.corner}px`;
  }

  function current(): Frame {
    const element = picture.current!;
    const view = root.current!.getBoundingClientRect();
    const rect = element.getBoundingClientRect();
    const { scale } = state.current.zoom;
    return { x: rect.left - view.left, y: rect.top - view.top, width: rect.width, height: rect.height,
      corner: (parseFloat(element.style.borderRadius) || 0) * scale };
  }

  function sourceFrame(): Frame | undefined {
    if (!source?.isConnected) return undefined;
    const rect = source.getBoundingClientRect();
    if (!rect.width || !rect.height) return undefined;
    const view = root.current!.getBoundingClientRect();
    // A card reached by paging may lie outside the part of the conversation on screen.
    if (rect.bottom < view.top || rect.top > view.bottom) return undefined;
    return { x: rect.left - view.left, y: rect.top - view.top, width: rect.width, height: rect.height, corner: sourceCorner };
  }

  function animate(to: Frame, extra: { backdrop?: number; background?: string; fade?: boolean; spring?: boolean } = {}) {
    const element = picture.current!;
    const from = current();
    resetZoom();
    place(to);
    const timing = { duration: extra.spring ? 350 : duration, easing: extra.spring ? "cubic-bezier(0.2, 0.9, 0.1, 1)" : easing };
    const moves = [element.animate([frameStyle(from), frameStyle(to)], timing)];
    if (extra.fade) moves.push(element.animate([{ opacity: element.style.opacity || "1" }, { opacity: "0" }], { ...timing, fill: "forwards" }));
    if (extra.backdrop !== undefined || extra.background) {
      const layer = backdrop.current!;
      const before = { opacity: getComputedStyle(layer).opacity, backgroundColor: getComputedStyle(layer).backgroundColor };
      if (extra.backdrop !== undefined) layer.style.opacity = String(extra.backdrop);
      if (extra.background) layer.style.backgroundColor = extra.background;
      moves.push(layer.animate([before, { opacity: layer.style.opacity, backgroundColor: layer.style.backgroundColor }], timing));
    }
    state.current.moving = true;
    return Promise.all(moves.map((move) => move.finished.catch(() => undefined))).then(() => { state.current.moving = false; });
  }

  function resetZoom() {
    state.current.zoom = { scale: 1, x: 0, y: 0 };
    applyZoom();
  }

  function applyZoom() {
    const { scale, x, y } = state.current.zoom;
    const element = picture.current;
    if (element) element.style.transform = scale === 1 && !x && !y ? "" : `translate(${x}px, ${y}px) scale(${scale})`;
  }

  // Measure the picture, then fly it out of the card.
  useLayoutEffect(() => {
    let live = true;
    const card = source;
    const probe = new Image();
    probe.src = thumbnail ?? src;
    const cardImage = card instanceof HTMLImageElement ? card : card?.querySelector("img");
    const start = () => {
      if (!live || !root.current || state.current.ready) return;
      const width = size?.width || probe.naturalWidth || cardImage?.naturalWidth || card?.clientWidth || 1;
      const height = size?.height || probe.naturalHeight || cardImage?.naturalHeight || card?.clientHeight || 1;
      state.current.size = { width, height };
      state.current.ready = true;
      const target = resting();
      const from = sourceFrame();
      const element = picture.current!;
      element.style.visibility = "visible";
      backdrop.current!.style.backgroundColor = ground();
      if (!from || reduce) {
        place(target);
        element.animate([{ opacity: 0 }, { opacity: 1 }], { duration, easing });
      } else {
        place(target);
        element.animate([frameStyle(from), frameStyle(target)], { duration, easing });
        // The page is about 28% darker a tenth of a second in and clear again by a quarter second.
        shade.current!.animate([{ opacity: 0 }, { opacity: 0.28, offset: 0.4 }, { opacity: 0 }], { duration: 240, easing: "ease-in-out" });
      }
      backdrop.current!.style.opacity = "1";
      backdrop.current!.animate([{ opacity: 0 }, { opacity: 1 }], { duration, easing });
      if (card) card.style.visibility = "hidden";
      setChrome(true);
      closeButton.current?.focus({ preventScroll: true });
    };
    if (probe.complete && probe.naturalWidth) start();
    else {
      probe.onload = start;
      probe.onerror = start;
    }
    return () => {
      live = false;
    };
    // Runs once for the opened picture.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // The card of the shown picture stays empty until the picture is back.
  useLayoutEffect(() => {
    if (!source) return;
    if (state.current.ready) source.style.visibility = "hidden";
    return () => { source.style.visibility = ""; };
  }, [source]);

  // Another picture has taken the middle: it goes on from there, under its stand-in until it is drawn.
  const drawn = useRef(src);
  useLayoutEffect(() => {
    if (drawn.current === src) return;
    drawn.current = src;
    if (size?.width && size.height) state.current.size = { width: size.width, height: size.height };
    const first = thumbnail ?? src;
    setShown(first);
    resetZoom();
    place(resting());
    let live = true;
    const image = new Image();
    image.src = first;
    void image.decode().catch(() => undefined).then(() => requestAnimationFrame(() => { if (live) hideSides(); }));
    return () => { live = false; };
  }, [src]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!size?.width || !size.height) return;
    state.current.size = { width: size.width, height: size.height };
    if (state.current.ready && !state.current.closing && !state.current.moving) place(resting());
  }, [size?.width, size?.height]); // eslint-disable-line react-hooks/exhaustive-deps

  // The full picture replaces the card's copy once it has loaded; its own size wins.
  useEffect(() => {
    if (!thumbnail || thumbnail === src) return;
    const full = new Image();
    full.onload = () => {
      if (!full.naturalWidth) return;
      state.current.size = { width: full.naturalWidth, height: full.naturalHeight };
      setShown(src);
      if (state.current.ready && !state.current.closing && !state.current.moving && state.current.zoom.scale === 1) place(resting());
    };
    full.src = src;
  }, [src, thumbnail]);

  // A rotation or resize keeps the picture fitted.
  useEffect(() => {
    const fit = () => { if (state.current.ready && !state.current.closing) { resetZoom(); place(resting()); } };
    window.addEventListener("resize", fit);
    return () => window.removeEventListener("resize", fit);
  });

  // The picture follows the app it is given: the keyboard, another set of bars.
  const placed = useRef(stage);
  useEffect(() => {
    if (placed.current === stage) return;
    placed.current = stage;
    const now = state.current;
    if (now.ready && !now.closing && !now.filled) void animate(resting());
  }, [stage]); // eslint-disable-line react-hooks/exhaustive-deps

  function close() {
    const now = state.current;
    if (!now.ready || now.closing) return;
    now.closing = true;
    setLeaving(true);
    setChrome(false);
    setFilled(false);
    const to = sourceFrame();
    const done = () => {
      if (source) source.style.visibility = "";
      source?.focus({ preventScroll: true });
      latestClosed.current();
    };
    if (!to || reduce) void animate(current(), { backdrop: 0, fade: true }).then(done);
    else void animate(to, { backdrop: 0 }).then(done);
  }

  const sides = () => [[-1, previous.current], [1, next.current]] as const;

  function hideSides() {
    for (const [, side] of sides()) if (side) side.style.visibility = "hidden";
  }

  function sideFrame(side: HTMLImageElement, step: number, shift: number): Frame {
    const rest = resting(undefined, { width: side.naturalWidth || 300, height: side.naturalHeight || 400 });
    // Neighbours stay a little apart when they fill the screen.
    return { ...rest, x: rest.x + step * (root.current!.clientWidth + (state.current.filled ? 24 : 0)) + shift };
  }

  /** Carries the picture and its neighbours sideways. */
  function slide(start: Frame, dx: number) {
    const shift = (dx > 0 ? neighbours?.previous : neighbours?.next) ? dx : dx * 0.3;
    place({ ...start, x: start.x + shift });
    for (const [step, side] of sides()) if (side) Object.assign(side.style, frameStyle(sideFrame(side, step, shift)), { visibility: "visible" });
    return shift;
  }

  function turn(step: -1 | 0 | 1, start: Frame, shift: number) {
    const width = root.current!.clientWidth + (state.current.filled ? 24 : 0);
    const timing = { duration, easing };
    const moves = [picture.current!.animate([{ transform: "none" }, { transform: `translateX(${start.x - step * width - parseFloat(picture.current!.style.left)}px)` }], { ...timing, fill: "forwards" })];
    for (const [at, side] of sides()) if (side) {
      const to = sideFrame(side, at, -step * width);
      moves.push(side.animate([frameStyle(sideFrame(side, at, shift)), frameStyle(to)], timing));
      Object.assign(side.style, frameStyle(to));
    }
    state.current.moving = true;
    void Promise.all(moves.map((move) => move.finished.catch(() => undefined))).then(() => {
      if (!root.current) return;
      state.current.moving = false;
      const taken = step === -1 ? previous.current : step === 1 ? next.current : null;
      if (step && taken) {
        state.current.size = { width: taken.naturalWidth || 300, height: taken.naturalHeight || 400 };
        // The stand-in keeps its picture while the page below it changes.
        flushSync(() => onPage?.(step));
      } else {
        place(start);
        hideSides();
      }
      moves[0].cancel();
    });
  }

  function toggleFill() {
    const now = state.current;
    if (!now.ready || now.closing || now.moving) return;
    now.filled = !now.filled;
    setChrome(!now.filled);
    setFilled(now.filled);
    void animate(resting(), { background: now.filled ? "#000000" : ground() });
  }

  function page(step: -1 | 1) {
    const now = state.current;
    if (!now.ready || now.moving || now.closing || locked || !(step < 0 ? neighbours?.previous : neighbours?.next)) return;
    const start = current();
    turn(step, start, slide(start, 0));
  }

  useEffect(() => {
    const keys = (event: KeyboardEvent) => {
      if (!stage && onPage && !event.defaultPrevented && (event.key === "ArrowLeft" || event.key === "ArrowRight")) {
        event.preventDefault();
        page(event.key === "ArrowLeft" ? -1 : 1);
      }
      if (event.key === "Escape" && !event.defaultPrevented) { event.preventDefault(); (escape ?? close)(); } };
    window.addEventListener("keydown", keys);
    return () => window.removeEventListener("keydown", keys);
  });

  // Gestures: tap fills, a vertical drag closes, two fingers pinch, one finger pans a zoomed picture.
  const pointers = useRef(new Map<number, { x: number; y: number }>());
  const gesture = useRef<{
    kind: "pending" | "drag" | "page" | "pan" | "pinch"; startX: number; startY: number; start: Frame; moved: boolean;
    samples: { t: number; x: number; y: number }[]; pinch?: { distance: number; scale: number; x: number; y: number; mid: { x: number; y: number } };
    zoom: { scale: number; x: number; y: number };
  }>(undefined);

  function pinchInfo() {
    const [a, b] = [...pointers.current.values()];
    return { distance: Math.hypot(a.x - b.x, a.y - b.y), mid: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 } };
  }

  function down(event: ReactPointerEvent<HTMLDivElement>) {
    const now = state.current;
    if (!now.ready || now.closing || now.moving || (event.target as HTMLElement).closest("button, [data-hero-chrome]")) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    pointers.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
    if (pointers.current.size === 2) {
      // A second finger does not stop pictures that already move sideways, nor zoom a video.
      if (gesture.current?.kind === "page" || media) return;
      const info = pinchInfo();
      gesture.current = { ...(gesture.current ?? { startX: 0, startY: 0, start: current(), samples: [] }), kind: "pinch", moved: true,
        zoom: { ...now.zoom }, pinch: { distance: info.distance, scale: now.zoom.scale, x: now.zoom.x, y: now.zoom.y, mid: info.mid } };
      return;
    }
    if (pointers.current.size > 2) return;
    gesture.current = { kind: now.zoom.scale > 1.01 ? "pan" : "pending", startX: event.clientX, startY: event.clientY,
      start: current(), moved: false, samples: [{ t: event.timeStamp, x: event.clientX, y: event.clientY }], zoom: { ...now.zoom } };
  }

  function move(event: ReactPointerEvent<HTMLDivElement>) {
    if (!pointers.current.has(event.pointerId) || !gesture.current) return;
    pointers.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
    const g = gesture.current;
    const now = state.current;
    if (g.kind === "pinch" && g.pinch && pointers.current.size >= 2) {
      const info = pinchInfo();
      const scale = clamp(g.pinch.scale * info.distance / Math.max(g.pinch.distance, 1), 0.6, 4);
      // Keep the point under the fingers in place while scaling around the picture's untransformed centre.
      const element = picture.current!;
      const offset = rootOffset();
      const centre = { x: parseFloat(element.style.left) + parseFloat(element.style.width) / 2 + offset.x,
        y: parseFloat(element.style.top) + parseFloat(element.style.height) / 2 + offset.y };
      const ratio = scale / g.pinch.scale;
      const anchorX = g.pinch.mid.x - centre.x - g.pinch.x, anchorY = g.pinch.mid.y - centre.y - g.pinch.y;
      now.zoom = { scale, x: g.pinch.x + anchorX * (1 - ratio) + (info.mid.x - g.pinch.mid.x), y: g.pinch.y + anchorY * (1 - ratio) + (info.mid.y - g.pinch.mid.y) };
      element.style.borderRadius = `${(now.filled ? 0 : corner) / Math.max(scale, 1)}px`;
      applyZoom();
      return;
    }
    const dx = event.clientX - g.startX, dy = event.clientY - g.startY;
    if (!g.moved && Math.hypot(dx, dy) > 8) {
      g.moved = true;
      if (g.kind === "pending") {
        if (!locked && Math.abs(dy) > Math.abs(dx)) {
          g.kind = "drag";
          setChrome(false);
        } else if (!locked && (neighbours?.previous || neighbours?.next)) g.kind = "page";
        else g.kind = "pan";
      }
    }
    g.samples.push({ t: event.timeStamp, x: event.clientX, y: event.clientY });
    if (g.samples.length > 6) g.samples.shift();
    if (g.kind === "pan" && now.zoom.scale > 1.01) {
      now.zoom = { ...now.zoom, x: g.zoom.x + dx, y: g.zoom.y + dy };
      applyZoom();
    } else if (g.kind === "page") {
      slide(g.start, dx);
    } else if (g.kind === "drag") {
      const height = root.current!.clientHeight;
      const progress = Math.min(1, Math.abs(dy) / Math.max(height * 0.5, 1));
      const scale = 1 - 0.3 * progress;
      const restingCorner = now.filled ? 0 : corner;
      place({
        x: g.start.x + g.start.width / 2 + dx - g.start.width * scale / 2,
        y: g.start.y + g.start.height / 2 + dy - g.start.height * scale / 2,
        width: g.start.width * scale, height: g.start.height * scale,
        // A filled picture picks its corners back up on the way to the card.
        corner: restingCorner + (sourceCorner - restingCorner) * Math.min(1, progress * 3),
      });
      backdrop.current!.style.opacity = String(1 - progress);
    }
  }

  function up(event: ReactPointerEvent<HTMLDivElement>) {
    if (!pointers.current.delete(event.pointerId)) return;
    const g = gesture.current;
    if (!g) return;
    const now = state.current;
    if (g.kind === "pinch") {
      if (pointers.current.size > 0) {
        // One finger left: carry on panning from here.
        const [rest] = [...pointers.current.values()];
        gesture.current = { ...g, kind: "pan", startX: rest.x, startY: rest.y, zoom: { ...now.zoom }, pinch: undefined };
        return;
      }
      gesture.current = undefined;
      if (now.zoom.scale < 1.01) {
        const element = picture.current!;
        const before = element.style.transform;
        resetZoom();
        element.style.borderRadius = `${now.filled ? 0 : corner}px`;
        if (before) element.animate([{ transform: before }, { transform: "none" }], { duration: 250, easing });
      }
      return;
    }
    if (pointers.current.size > 0) return;
    gesture.current = undefined;
    if (!g.moved) {
      if (event.type !== "pointerup") return;
      if (centreTap && !now.filled) {
        const at = picture.current!.getBoundingClientRect();
        if (Math.hypot(event.clientX - at.left - at.width / 2, event.clientY - at.top - at.height / 2) <= 36) { centreTap(); return; }
      }
      if (!tap) { toggleFill(); return; }
      const bounds = picture.current!.getBoundingClientRect();
      const x = (event.clientX - bounds.left) / bounds.width, y = (event.clientY - bounds.top) / bounds.height;
      tap(x >= 0 && x <= 1 && y >= 0 && y <= 1 ? { x: Math.round(x * 1e4) / 1e4, y: Math.round(y * 1e4) / 1e4 } : undefined);
      return;
    }
    if (g.kind === "page") {
      const dx = event.clientX - g.startX;
      const before = g.samples[0], after = g.samples.at(-1)!;
      const projected = dx + (after.x - before.x) / Math.max((after.t - before.t) / 1000, 0.001) * 0.2;
      const step = projected > 0 ? -1 : 1;
      const turns = event.type === "pointerup" && Math.abs(projected) > root.current!.clientWidth / 2 && (step < 0 ? neighbours?.previous : neighbours?.next);
      turn(turns ? step : 0, g.start, slide(g.start, dx));
      return;
    }
    if (g.kind !== "drag") return;
    const dy = event.clientY - g.startY;
    const first = g.samples[0], last = g.samples.at(-1)!;
    const velocity = (last.y - first.y) / Math.max((last.t - first.t) / 1000, 0.001);
    const flung = Math.abs(velocity) > 700 && (velocity > 0) === (dy > 0);
    if (event.type === "pointerup" && (Math.abs(dy) > 90 || flung)) close();
    else {
      setChrome(!now.filled);
      void animate(g.start, { backdrop: 1, spring: true });
    }
  }

  function rootOffset() {
    const rect = root.current!.getBoundingClientRect();
    return { x: rect.left, y: rect.top };
  }

  // Trackpad pinch arrives as a wheel with Ctrl held; the listener is not passive so the page itself does not zoom.
  useEffect(() => {
    const view = root.current;
    if (!view) return;
    const wheel = (event: WheelEvent) => {
      if (!event.ctrlKey) return;
      event.preventDefault();
      const now = state.current;
      if (!now.ready || now.closing || now.moving || media) return;
      const scale = clamp(now.zoom.scale * Math.exp(-event.deltaY / 100), 1, 4);
      now.zoom = scale === 1 ? { scale, x: 0, y: 0 } : { ...now.zoom, scale };
      picture.current!.style.borderRadius = `${(now.filled ? 0 : corner) / scale}px`;
      applyZoom();
    };
    view.addEventListener("wheel", wheel, { passive: false });
    return () => view.removeEventListener("wheel", wheel);
  });

  return createPortal(
    <div ref={root} role="dialog" aria-modal="true" aria-label={label} data-testid="image-hero" data-theme={stage ? "dark" : undefined}
      className={cn(stage ? "z-50" : "z-[80]", "fixed inset-0 touch-none overflow-hidden select-none [-webkit-touch-callout:none]")}
      onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
      <div ref={backdrop} aria-hidden="true" className="absolute inset-0 opacity-0" />
      <div ref={shade} aria-hidden="true" className="pointer-events-none absolute inset-0 bg-black opacity-0" />
      <div ref={picture} className="invisible absolute origin-center will-change-[left,top,width,height]">
        <img src={shown} alt="" draggable={false} className="size-full rounded-[inherit] object-cover" />
        {media}
        {overlay && <div inert={!chrome} className={cn("absolute inset-0 rounded-[inherit] motion-safe:transition-opacity motion-safe:duration-200", !chrome && "opacity-0")}>{overlay}</div>}
      </div>
      {([["previous", previous], ["next", next]] as const).map(([side, ref]) => neighbours?.[side] && <img key={side} ref={ref} src={neighbours[side]} alt="" draggable={false}
        className="pointer-events-none invisible absolute object-cover" />)}
      {!stage && chrome && onPage && ([-1, 1] as const).map(step => (step < 0 ? neighbours?.previous : neighbours?.next) &&
        <Button key={step} variant="glass" size="icon" aria-label={step < 0 ? "上一张" : "下一张"}
          className={cn("absolute top-1/2 -translate-y-1/2 rounded-full", step < 0 ? "left-4" : "right-4")}
          onPointerDown={event => event.stopPropagation()} onClick={() => page(step)}>{step < 0 ? "‹" : "›"}</Button>)}
      {bars ? <div inert={!chrome} className={cn("contents *:motion-safe:transition-opacity *:motion-safe:duration-200", !chrome && "*:opacity-0")}>{bars(close)}</div> : <Button ref={closeButton} type="button" variant="glass" aria-label="关闭" tabIndex={chrome ? 0 : -1}
        className={cn("absolute start-5 top-[var(--bar-inset)] size-11 rounded-full bg-card/60 p-0 motion-safe:transition-opacity motion-safe:duration-200",
          chrome ? "opacity-100" : "pointer-events-none opacity-0")}
        onClick={close}>
        <Glyph name="close" size={26} />
      </Button>}
      {actions && <div onPointerDown={(event) => event.stopPropagation()}
        className={cn(glassSurface, "absolute end-5 top-[var(--bar-inset)] flex h-11 items-center bg-card/60 text-foreground motion-safe:transition-opacity motion-safe:duration-200",
          chrome ? "opacity-100" : "pointer-events-none opacity-0")}>
        <button type="button" aria-label="下载图片" tabIndex={chrome ? 0 : -1} className="grid h-11 w-[45px] place-items-center" onClick={actions.download}>
          <ArrowDownToLine aria-hidden="true" className="size-[22px]" strokeWidth={2} />
        </button>
        <DropdownMenu.Root modal={false}>
          <DropdownMenu.Trigger asChild>
            <button type="button" aria-label="图片操作" tabIndex={chrome ? 0 : -1} className="grid h-11 w-[45px] place-items-center"><Glyph name="more" size={26} /></button>
          </DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content align="end" sideOffset={6} collisionPadding={12} aria-label="图片操作" className={cn(pressMenuPanel, "z-[90]")}>
              {actions.copy && <DropdownMenu.Item className={pressMenuRow} onSelect={actions.copy}><Glyph name="copy" size={18} />复制</DropdownMenu.Item>}
              <DropdownMenu.Item className={pressMenuRow} onSelect={actions.share}><Glyph name="share" size={18} />分享</DropdownMenu.Item>
              <DropdownMenu.Separator className="mx-2 my-1 h-px bg-secondary" />
              <DropdownMenu.Item className={cn(pressMenuRow, pressMenuDestructive)} onSelect={() => { close(); actions.remove(); }}><Glyph name="trash" size={18} />删除</DropdownMenu.Item>
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
      </div>}
    </div>,
    document.body,
  );
}

type Frame = { x: number; y: number; width: number; height: number; corner: number };

function frameStyle(frame: Frame): Keyframe {
  return { left: `${frame.x}px`, top: `${frame.y}px`, width: `${frame.width}px`, height: `${frame.height}px`, borderRadius: `${frame.corner}px` };
}

function clamp(value: number, min: number, max: number) {
  return Math.min(Math.max(value, min), Math.max(min, max));
}

function safeArea(view: HTMLElement) {
  const probe = document.createElement("div");
  probe.style.cssText = "position:absolute;visibility:hidden;pointer-events:none;padding:env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left)";
  view.append(probe);
  const style = getComputedStyle(probe);
  const insets = { top: parseFloat(style.paddingTop) || 0, right: parseFloat(style.paddingRight) || 0,
    bottom: parseFloat(style.paddingBottom) || 0, left: parseFloat(style.paddingLeft) || 0 };
  probe.remove();
  return insets;
}
