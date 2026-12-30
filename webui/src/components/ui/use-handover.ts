import { useLayoutEffect, type RefObject } from "react";

const levels = 4;

/**
 * For a loading ring or a skeleton: when it leaves the page, a copy fades out in its place and whatever took its place
 * fades in. Nothing happens when another placeholder follows, when the whole page goes, or under reduced motion.
 */
export function useHandover(ref: RefObject<HTMLElement | null>) {
  useLayoutEffect(() => {
    const placeholder = ref.current;
    if (!placeholder) return;
    return () => {
      const box = placeholder.getBoundingClientRect();
      const opacity = getComputedStyle(placeholder).opacity;
      const parents: { node: Element; children: Set<Element> }[] = [];
      for (let node = placeholder.parentElement; node && parents.length < levels; node = node.parentElement) {
        parents.push({ node, children: new Set(node.children) });
      }
      // Runs once the commit is done, before the browser paints it.
      queueMicrotask(() => {
        if (placeholder.isConnected || matchMedia("(prefers-reduced-motion: reduce)").matches) return;
        const parent = parents.find(({ node }) => node.isConnected);
        if (!parent) return;
        const arrived = [...parent.node.children].filter((child) => !parent.children.has(child));
        if (arrived.some((child) => child.matches("[data-placeholder]") || child.querySelector("[data-placeholder]"))) return;
        for (const child of arrived.slice(0, 60)) child.animate({ opacity: ["0", getComputedStyle(child).opacity] }, { duration: 240, easing: "ease-in-out" });
        if (!box.width || Number(opacity) === 0) return;
        const copy = placeholder.cloneNode(true) as HTMLElement;
        for (const name of ["role", "aria-label", "data-testid", "data-placeholder"]) copy.removeAttribute(name);
        copy.setAttribute("aria-hidden", "true");
        Object.assign(copy.style, {
          position: "fixed", left: `${box.left}px`, top: `${box.top}px`, width: `${box.width}px`, height: `${box.height}px`,
          margin: "0", minHeight: "0", zIndex: "2147483000", pointerEvents: "none", animation: "none",
        });
        document.body.append(copy);
        const leaving = copy.animate({ opacity: [opacity, "0"] }, { duration: 200, easing: "ease-out", fill: "forwards" });
        leaving.onfinish = leaving.oncancel = () => copy.remove();
      });
    };
  }, [ref]);
}
