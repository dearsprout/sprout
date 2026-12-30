export type Direction = "open" | "close";

const openDuration = 481.667;
const closeShellDuration = 274.1665;
const closeDuration = 404;

type ProfileFrame = readonly [elapsed: number, width: number, top: number, bottom: number];

// Normalized card edges by elapsed time, for the opening and closing motion.
const openFrames: readonly ProfileFrame[] = [
  [0, 0, 0, 0],
  [8.333, 0.139785, -0.114286, 0.096939],
  [36.667, 0.247312, -0.214286, 0.206633],
  [70, 0.467742, -0.185714, 0.415816],
  [105, 0.634409, 0.057143, 0.594388],
  [130, 0.693548, 0.185714, 0.677296],
  [148.333, 0.747312, 0.314286, 0.739796],
  [174.1665, 0.790323, 0.442857, 0.792092],
  [201.667, 0.827957, 0.542857, 0.835459],
  [218.333, 0.854839, 0.642857, 0.871173],
  [236.667, 0.876344, 0.714286, 0.899235],
  [253.333, 0.908602, 0.828571, 0.940051],
  [305, 0.951613, 0.942857, 0.979592],
  [373.333, 0.978495, 0.985714, 0.993622],
  [openDuration, 1, 1, 1],
];

const closeFrames: readonly ProfileFrame[] = [
  [0, 0, 0, 0],
  [9.1665, 0.172043, 0.5, 0.081633],
  [27.4995, 0.344086, 0.6, 0.266582],
  [44.1665, 0.440860, 0.657143, 0.382653],
  [60.8335, 0.537634, 0.728571, 0.487245],
  [95.8335, 0.704301, 0.842857, 0.665816],
  [114.1665, 0.768817, 0.9, 0.738520],
  [130.8335, 0.827957, 0.942857, 0.797194],
  [147.4995, 0.870968, 0.971429, 0.846939],
  [164.1665, 0.903226, 1, 0.887755],
  [199.1665, 0.951613, 1.014286, 0.942602],
  [234.1665, 0.991935, 1.014286, 0.978316],
  [252.4995, 1, 1, 0.996173],
  [closeShellDuration, 1, 1, 1],
  [closeDuration, 1, 1, 1],
];

function ramp(elapsed: number, begin: number, end: number) {
  return Math.max(0, Math.min(1, (elapsed - begin) / (end - begin)));
}

export function animateProfile(direction: Direction, surface: HTMLElement, content: HTMLElement,
  portrait: HTMLElement, overlay: HTMLElement, anchor: DOMRect) {
  const frame = surface.getBoundingClientRect();
  if (!frame.width || !frame.height) return [];
  const opening = direction === "open";
  const duration = opening ? openDuration : closeDuration;
  const sourceLeft = anchor.left - frame.left;
  const sourceTop = anchor.top - frame.top;
  const sourceBottom = anchor.bottom - frame.top;
  const sourceRadius = Math.min(anchor.width, anchor.height) / 2;
  const towardFull = (progress: number) => opening ? progress : 1 - progress;

  const frames = (opening ? openFrames : closeFrames).map(([elapsed, width, top, bottom]) => {
    const widthProgress = towardFull(width);
    const cardWidth = anchor.width + (frame.width - anchor.width) * widthProgress;
    const cardTop = sourceTop * (1 - towardFull(top));
    const cardBottom = sourceBottom + (frame.height - sourceBottom) * towardFull(bottom);
    const cardHeight = Math.max(1, cardBottom - cardTop);
    const scaleX = cardWidth / frame.width;
    const scaleY = cardHeight / frame.height;
    const cardLeft = sourceLeft * (1 - widthProgress);
    const roundness = widthProgress === 1 ? 0 :
      sourceRadius * (1 - widthProgress) + frame.width * 0.115 * Math.sin(Math.PI * widthProgress);
    const radius = Math.min(roundness, cardWidth / 2, cardHeight / 2);
    const shadow = 0.72 * widthProgress * (1 - widthProgress);
    const transform = widthProgress === 1 ? "none" :
      `translate(${cardLeft}px, ${cardTop}px) scale(${scaleX}, ${scaleY})`;

    return { elapsed, offset: elapsed / duration, transform, scaleX, scaleY,
      borderRadius: `${radius / scaleX}px / ${radius / scaleY}px`,
      boxShadow: `0 12px 32px rgb(0 0 0 / ${shadow})` };
  });
  const timing: KeyframeAnimationOptions = { duration, fill: "both" };
  const shellColor = opening ? undefined : getComputedStyle(surface).backgroundColor;
  const shape = surface.animate(frames.map(({ elapsed, offset, transform, borderRadius, boxShadow }) => ({
    offset, transform, borderRadius, boxShadow,
    ...(opening ? {} : { backgroundColor: elapsed < closeShellDuration ? shellColor : "transparent" }),
  })), { ...timing, id: "profile-surface" });

  const picture = portrait.animate(frames.map(({ elapsed, offset, scaleX, scaleY }) => ({
    offset, transform: `scaleY(${scaleX / scaleY})`,
    opacity: opening ? 1 - ramp(elapsed, 10, 100) :
      ramp(elapsed, 6, 96) * (1 - ramp(elapsed, closeShellDuration, closeDuration)),
  })), timing);
  const details = content.animate(opening
    ? [{ opacity: 0 }, { opacity: 0, offset: 18 / duration }, { opacity: 1, offset: 97 / duration }, { opacity: 1 }]
    : [{ opacity: 1 }, { opacity: 1, offset: 13 / duration }, { opacity: 0, offset: 97 / duration }, { opacity: 0 }], timing);
  const backdrop = overlay.animate(opening
    ? [{ opacity: 0 }, { opacity: 1, offset: 163 / duration }, { opacity: 1 }]
    : [{ opacity: 1 }, { opacity: 1, offset: 24 / duration }, { opacity: 0, offset: closeShellDuration / duration }, { opacity: 0 }], timing);
  return [shape, picture, details, backdrop];
}

export function reverseProfileOpening(animations: Animation[]) {
  // Resume from the current frame at the card-shell close speed.
  for (const animation of animations) {
    animation.reverse();
    animation.updatePlaybackRate(-openDuration / closeShellDuration);
  }
}
