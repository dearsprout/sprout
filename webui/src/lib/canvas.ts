import { useEffect, useRef } from "react";
import { phoneQuery } from "./phone.ts";

/**
 * The colour behind the app. A web page cannot draw under the iOS status bar: the system paints that strip itself, from
 * the bar fixed to the top edge (`#status-edge` in index.html) and the page's background. Both always get the colour of
 * what touches the top edge: the page itself, or whatever covers it for a while (the black feed editor, a full-screen
 * page, a sheet's dim). The newest cover wins.
 */
const wide = "#fcfcfc";
const phone = "#f8f8f8";
const dark = "#171717";
const hasDOM = typeof window !== "undefined" && typeof document !== "undefined";
const phoneMedia = hasDOM ? window.matchMedia?.(phoneQuery) : undefined;
/** `index` is the cover's current place in the stack; those below it may close first. */
type Cover = (index: number) => string | undefined;
const covers: Cover[] = [];

export function canvasColor() {
  return document.documentElement.dataset.theme === "dark" ? dark : phoneMedia?.matches ? phone : wide;
}

function colorUpTo(count: number): string {
  for (let index = count - 1; index >= 0; index--) {
    const color = covers[index](index);
    if (color) return color;
  }
  return canvasColor();
}

function paintCanvas() {
  const color = colorUpTo(covers.length);
  document.querySelector('meta[name="theme-color"]')?.setAttribute("content", color);
  if (document.body) document.body.style.backgroundColor = color;
  const edge = document.getElementById?.("status-edge");
  if (edge) edge.style.backgroundColor = color;
}

phoneMedia?.addEventListener?.("change", paintCanvas);
// `browser-theme` switches `data-theme` on the root.
if (hasDOM && typeof MutationObserver !== "undefined") new MutationObserver(paintCanvas).observe(document.documentElement, { attributeFilter: ["data-theme"] });

/** Puts a colour behind the status bar, on phones, until the returned function runs. It is read again when the theme changes. */
function coverCanvas(cover: Cover) {
  if (!phoneMedia?.matches) return undefined;
  covers.push(cover);
  paintCanvas();
  return () => {
    covers.splice(covers.indexOf(cover), 1);
    paintCanvas();
  };
}

export function useCanvasCover(color?: string | Cover) {
  const current = useRef(color);
  const covered = Boolean(color);
  // A new colour keeps its place below whatever opened later.
  useEffect(() => {
    current.current = color;
    paintCanvas();
  }, [color]);
  useEffect(() => covered ? coverCanvas((index) => typeof current.current === "function" ? current.current(index) : current.current) : undefined, [covered]);
}

/** What a dialog leaves at the top edge: its own background when it fills the screen, else the dimmed page. */
export function coverForDialog(content: HTMLElement, overlay: HTMLElement | null) {
  const layer = content.offsetTop <= 0 && content.offsetWidth >= window.innerWidth ? content : overlay;
  if (!layer) return undefined;
  // A full-screen sheet dims the page while it is still on its way up.
  const rise = layer === content ? content.getAnimations?.()[0] : undefined;
  let arrived = !rise || rise.playState !== "running";
  if (!arrived) void rise!.finished.then(() => { arrived = true; paintCanvas(); }, () => { arrived = true; paintCanvas(); });
  return coverCanvas((index) => blend(colorUpTo(index), getComputedStyle(arrived || !overlay ? layer : overlay).backgroundColor));
}

/** A scrim outside a dialog: the page dimmed by `color` for as long as the calling component is mounted. */
export function useCanvasDim(color: string) {
  useEffect(() => coverCanvas((index) => blend(colorUpTo(index), color)), [color]);
}

/** Colours painted over each other, as plain `rgb()`: page colours may use forms a status bar does not read. */
export function blend(...layers: string[]) {
  const pixel = document.createElement("canvas");
  pixel.width = pixel.height = 1;
  const paint = pixel.getContext("2d");
  if (!paint) return undefined;
  for (const layer of layers) {
    paint.fillStyle = layer;
    paint.fillRect(0, 0, 1, 1);
  }
  const [red, green, blue] = paint.getImageData(0, 0, 1, 1).data;
  return `rgb(${red}, ${green}, ${blue})`;
}
