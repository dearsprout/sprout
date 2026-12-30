import { isPhone } from "@/lib/phone"

/** How long a card waits for its content before it shows the loading ring instead. */
const patience = 300
/** Smaller changes, such as another line in a field, need no motion. */
const least = 16

/**
 * Keeps a centred desktop card from jumping while its content loads: it enters once the content is there, or after a
 * short wait, and any later change of height runs smoothly instead of moving both edges at once.
 */
export function steadySize(card: HTMLElement) {
  if (isPhone() || window.matchMedia("(prefers-reduced-motion: reduce)").matches) return
  const loading = () => card.querySelector("[data-placeholder]") !== null
  let height = card.offsetHeight
  let width = window.innerWidth
  let viewport = window.innerHeight
  let waiting = loading()
  let resize: Animation | undefined
  const enter = () => {
    if (!waiting) return
    waiting = false
    height = card.offsetHeight
    card.style.removeProperty("animation-play-state")
    changes.disconnect()
  }
  // The entrance starts fully transparent, so holding its first frame keeps the card out of sight.
  const changes = new MutationObserver(() => { if (!loading()) enter() })
  if (waiting) {
    card.style.animationPlayState = "paused"
    changes.observe(card, { childList: true, subtree: true })
  }
  const timer = window.setTimeout(enter, patience)
  const follow = () => {
    if (resize) return
    const next = card.offsetHeight
    const from = height
    const resized = width !== window.innerWidth || viewport !== window.innerHeight
    height = next
    width = window.innerWidth
    viewport = window.innerHeight
    if (waiting || resized || Math.abs(next - from) < least) return
    resize = card.animate([{ height: `${from}px`, overflow: "hidden" }, { height: `${next}px`, overflow: "hidden" }],
      { duration: 180, easing: "cubic-bezier(.15,1,.4,1)" })
    const done = () => { resize = undefined; follow() }
    resize.onfinish = done
  }
  const observer = new ResizeObserver(follow)
  observer.observe(card)
  return () => {
    window.clearTimeout(timer)
    changes.disconnect()
    observer.disconnect()
    if (resize) resize.onfinish = null
    card.style.removeProperty("animation-play-state")
  }
}
