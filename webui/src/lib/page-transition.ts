import { flushSync } from "react-dom";
import { canvasColor } from "./canvas";

type Kind = "push" | "pop" | "zoom";
let latest: ViewTransition | undefined;

/**
 * Runs `update` as one page change on phones (styles in index.css). The browser keeps a picture of the old page, so the
 * workspace may rebuild itself without the user seeing it. `zoom` grows the page out of `source`. Without support, or
 * with reduced motion, the page simply changes.
 */
export function changePage(kind: Kind, update: () => void, source?: HTMLElement | null) {
  const root = document.documentElement;
  if (!document.startViewTransition || document.visibilityState !== "visible" || window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
    update();
    return;
  }
  latest?.skipTransition();
  root.dataset.pageTransition = kind;
  if (document.querySelector('[data-transition="sheet"][data-state="open"]')) root.dataset.pageSheet = "";
  else delete root.dataset.pageSheet;
  root.style.setProperty("--sprout-transition-canvas", canvasColor());
  if (kind === "zoom") source?.style.setProperty("view-transition-name", "sprout-app");
  const transition = document.startViewTransition(() => {
    source?.style.removeProperty("view-transition-name");
    flushSync(update);
  });
  latest = transition;
  // A skipped transition still applied its update.
  void transition.ready.catch(() => undefined);
  void transition.finished.catch(() => undefined).then(() => {
    if (latest !== transition) return;
    latest = undefined;
    delete root.dataset.pageTransition;
    delete root.dataset.pageSheet;
    root.style.removeProperty("--sprout-transition-canvas");
  });
}
