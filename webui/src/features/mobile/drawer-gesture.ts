// Drag decisions for the mobile sidebar, matching the iOS WorkspaceDrawer:
// a closed drawer opens only from the left edge, an open one can be dragged from anywhere,
// the first 12 px decide between a horizontal drag and a vertical scroll, and the release
// settles to the nearer side after projecting the finger's velocity.

/** Width of the strip along the left edge that can start opening the drawer. */
export const drawerEdge = 24;
/** Movement before the direction is decided. */
export const drawerSlop = 12;
/** How far ahead the release velocity is projected, like SwiftUI's predicted end translation. */
const projection = 200;
const velocityWindow = 80;

type Sample = { x: number; t: number };

export type DrawerDrag = {
  phase: "pending" | "tracking" | "ignored";
  open: boolean;
  width: number;
  startOffset: number;
  startX: number;
  startY: number;
  dx: number;
  samples: Sample[];
};

/** Starts watching a touch or pointer. Returns undefined when it cannot move the drawer. */
export function beginDrawerDrag(x: number, y: number, t: number, { open, width, offset = open ? width : 0 }: { open: boolean; width: number; offset?: number }): DrawerDrag | undefined {
  if (width <= 0 || (!open && offset <= 0 && x > drawerEdge)) return undefined;
  return { phase: "pending", open, width, startOffset: Math.min(Math.max(offset, 0), width), startX: x, startY: y, dx: 0, samples: [{ x, t }] };
}

export function moveDrawerDrag(drag: DrawerDrag, x: number, y: number, t: number): DrawerDrag {
  if (drag.phase === "ignored") return drag;
  const dx = x - drag.startX;
  const dy = y - drag.startY;
  const samples = [...drag.samples.filter((sample) => t - sample.t <= velocityWindow), { x, t }];
  if (drag.phase === "pending") {
    if (Math.max(Math.abs(dx), Math.abs(dy)) < drawerSlop) return { ...drag, samples };
    const horizontal = Math.abs(dx) > Math.abs(dy);
    // A closed drawer only follows a drag toward the content; an open one follows either way.
    const tracking = horizontal && (drag.open || drag.startOffset > 0 || dx > 0);
    return { ...drag, phase: tracking ? "tracking" : "ignored", dx: tracking ? dx : 0, samples };
  }
  return { ...drag, dx, samples };
}

/** How far the page is pushed aside, between 0 and the drawer width. */
export function drawerOffset(drag: DrawerDrag) {
  if (drag.phase !== "tracking") return drag.open ? drag.width : 0;
  return Math.min(Math.max(drag.startOffset + drag.dx, 0), drag.width);
}

/** Whether the drawer ends open. A drag that never tracked leaves it as it was. */
export function settleDrawerDrag(drag: DrawerDrag, releasedAt?: number) {
  if (drag.phase !== "tracking") return drag.open;
  const first = drag.samples[0];
  const last = drag.samples[drag.samples.length - 1];
  const elapsed = last && first ? last.t - first.t : 0;
  const velocity = elapsed > 0 && (releasedAt ?? last.t) - last.t <= velocityWindow ? (last.x - first.x) / elapsed : 0;
  const end = drag.startOffset + drag.dx + velocity * projection;
  return end > drag.width / 2;
}
