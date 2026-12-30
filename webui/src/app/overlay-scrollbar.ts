// The desktop scrollbars: the native bar is hidden and never takes layout width; while an element scrolls a 4-point
// rounded knob (#8f8f8f, 4 points from the edge) fades in over the content and fades out shortly after. The knob can
// be dragged like the system overlay scroller. Only for fine pointers — touch keeps the platform behaviour.

const inset = 4;
const width = 4;
const minLength = 32;
const hideAfter = 900;

export function installOverlayScrollbars() {
  if (typeof window === "undefined" || !window.matchMedia("(pointer: fine)").matches) return;
  document.documentElement.dataset.overlayScrollbars = "";
  const knob = document.createElement("div");
  knob.setAttribute("aria-hidden", "true");
  knob.dataset.overlayScrollbar = "";
  document.body.append(knob);
  let target: Element | null = null;
  let timer = 0;
  let drag: { y: number; top: number; ratio: number } | undefined;

  const place = () => {
    if (!target || !target.isConnected) { knob.style.opacity = "0"; return; }
    const { scrollTop, scrollHeight, clientHeight } = target;
    if (scrollHeight <= clientHeight + 1) { knob.style.opacity = "0"; return; }
    const rect = target === document.scrollingElement ? { top: 0, right: window.innerWidth, height: window.innerHeight } : target.getBoundingClientRect();
    const track = rect.height - inset * 2;
    const length = Math.max(minLength, (clientHeight / scrollHeight) * track);
    const top = rect.top + inset + (scrollTop / (scrollHeight - clientHeight)) * (track - length);
    knob.style.cssText = `position:fixed;z-index:2147483000;left:${rect.right - inset - width}px;top:${top}px;width:${width}px;height:${length}px;opacity:1`;
  };
  const show = (element: Element) => {
    target = element;
    place();
    window.clearTimeout(timer);
    if (!drag) timer = window.setTimeout(() => { knob.style.opacity = "0"; }, hideAfter);
  };

  document.addEventListener("scroll", (event) => {
    const element = event.target instanceof Element ? event.target : document.scrollingElement;
    if (!element || (element instanceof HTMLElement && element.scrollHeight <= element.clientHeight + 1)) return;
    show(element);
  }, { capture: true, passive: true });
  window.addEventListener("resize", () => { if (knob.style.opacity === "1") place(); });

  knob.addEventListener("pointerdown", (event) => {
    if (!target) return;
    event.preventDefault();
    knob.setPointerCapture(event.pointerId);
    const rect = target.getBoundingClientRect();
    const track = rect.height - inset * 2;
    const length = knob.getBoundingClientRect().height;
    drag = { y: event.clientY, top: target.scrollTop, ratio: (target.scrollHeight - target.clientHeight) / Math.max(1, track - length) };
    window.clearTimeout(timer);
  });
  knob.addEventListener("pointermove", (event) => {
    if (!drag || !target) return;
    target.scrollTop = drag.top + (event.clientY - drag.y) * drag.ratio;
  });
  const end = () => {
    if (!drag) return;
    drag = undefined;
    if (target) show(target);
  };
  knob.addEventListener("pointerup", end);
  knob.addEventListener("pointercancel", end);
}
