// The desktop scrollbars: the native bar is hidden and never takes layout width; while an element scrolls a 4-point
// rounded knob (#8f8f8f, 4 points from the edge) fades in over the content and fades out shortly after. The knob can
// be dragged like the system overlay scroller. Only for fine pointers — touch keeps the platform behaviour.

const inset = 4;
const width = 4;
const minLength = 32;
const hideAfter = 900;
const inactiveAncestor = "[data-dialog-exit], [data-state='closed'], [inert], [hidden], [aria-hidden='true']";

function isActiveTarget(element: Element | null): element is Element {
  if (!element || !element.isConnected) return false;
  if (element !== document.scrollingElement && element.closest(inactiveAncestor)) return false;
  if (element.scrollHeight <= element.clientHeight + 1) return false;
  if (element !== document.scrollingElement) {
    const rect = element.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return false;
  }
  return true;
}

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
  let observing = false;

  const stopObserving = () => {
    if (!observing) return;
    observer.disconnect();
    observing = false;
  };

  const hide = (immediate = false) => {
    window.clearTimeout(timer);
    timer = 0;
    drag = undefined;
    stopObserving();
    if (immediate) {
      knob.style.transition = "none";
      knob.style.opacity = "0";
      void knob.offsetHeight;
      knob.style.removeProperty("transition");
    } else {
      knob.style.opacity = "0";
    }
    target = null;
  };

  const observer = new MutationObserver(() => {
    if (!isActiveTarget(target)) hide(true);
  });

  const place = () => {
    if (!isActiveTarget(target)) { hide(true); return; }
    const { scrollTop, scrollHeight, clientHeight } = target;
    const rect = target === document.scrollingElement ? { top: 0, right: window.innerWidth, height: window.innerHeight } : target.getBoundingClientRect();
    const track = rect.height - inset * 2;
    const length = Math.max(minLength, (clientHeight / scrollHeight) * track);
    const top = rect.top + inset + (scrollTop / (scrollHeight - clientHeight)) * (track - length);
    knob.style.cssText = `position:fixed;z-index:2147483000;left:${rect.right - inset - width}px;top:${top}px;width:${width}px;height:${length}px;opacity:1`;
  };

  const show = (element: Element) => {
    if (!isActiveTarget(element)) return;
    target = element;
    place();
    if (!observing) {
      observer.observe(document.body, {
        childList: true,
        subtree: true,
        attributes: true,
        attributeFilter: ["data-state", "data-dialog-exit", "inert", "hidden", "aria-hidden", "style", "class"],
      });
      observing = true;
    }
    window.clearTimeout(timer);
    if (!drag) timer = window.setTimeout(() => hide(false), hideAfter);
  };

  document.addEventListener("scroll", (event) => {
    const element = event.target instanceof Element ? event.target : document.scrollingElement;
    if (!isActiveTarget(element)) return;
    show(element);
  }, { capture: true, passive: true });
  window.addEventListener("resize", () => { if (knob.style.opacity === "1") place(); });

  knob.addEventListener("pointerdown", (event) => {
    if (!isActiveTarget(target)) { hide(true); return; }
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
    if (!isActiveTarget(target)) { hide(true); return; }
    target.scrollTop = drag.top + (event.clientY - drag.y) * drag.ratio;
  });
  const end = () => {
    if (!drag) return;
    drag = undefined;
    if (isActiveTarget(target)) show(target);
    else hide(true);
  };
  knob.addEventListener("pointerup", end);
  knob.addEventListener("pointercancel", end);
}
