import { test } from "node:test";
import assert from "node:assert/strict";
import { beginDrawerDrag, drawerOffset, moveDrawerDrag, settleDrawerDrag } from "../src/features/mobile/drawer-gesture.ts";

const width = 300;

function drag(points, { open = false } = {}) {
  const [[x, y, t], ...rest] = points;
  let state = beginDrawerDrag(x, y, t, { open, width });
  if (!state) return undefined;
  for (const [px, py, pt] of rest) state = moveDrawerDrag(state, px, py, pt);
  return state;
}

test("a closed drawer opens only from the left edge", () => {
  assert.equal(beginDrawerDrag(80, 400, 0, { open: false, width }), undefined);
  const fromEdge = drag([[10, 400, 0], [40, 402, 40], [190, 404, 200]]);
  assert.equal(fromEdge.phase, "tracking");
  assert.equal(drawerOffset(fromEdge), 180);
  assert.equal(settleDrawerDrag(fromEdge), true);
});

test("a vertical scroll starting at the edge is left to the page", () => {
  const scroll = drag([[10, 400, 0], [13, 380, 30], [16, 300, 80], [60, 200, 160]]);
  assert.equal(scroll.phase, "ignored");
  assert.equal(drawerOffset(scroll), 0);
  assert.equal(settleDrawerDrag(scroll), false);
});

test("nothing moves before the 12 px decision, and a closed drawer ignores a drag toward the edge", () => {
  const small = drag([[10, 400, 0], [20, 401, 40]]);
  assert.equal(small.phase, "pending");
  assert.equal(drawerOffset(small), 0);
  assert.equal(drag([[20, 400, 0], [4, 401, 40]]).phase, "ignored");
});

test("an open drawer follows a drag from anywhere and closes past the middle", () => {
  const closing = drag([[250, 300, 0], [230, 301, 100], [80, 305, 500], [60, 305, 600]], { open: true });
  assert.equal(closing.phase, "tracking");
  assert.equal(drawerOffset(closing), 110);
  assert.equal(settleDrawerDrag(closing), false);
});

test("a short drag settles back, but a quick flick of the same length completes", () => {
  const slow = drag([[10, 400, 0], [40, 400, 200], [110, 400, 700], [110, 400, 800]]);
  assert.equal(settleDrawerDrag(slow), false, "100 px of 300 with no speed stays closed");
  const flick = drag([[10, 400, 0], [40, 400, 20], [110, 400, 60]]);
  assert.equal(settleDrawerDrag(flick), true, "the projected end passes the middle");
});

test("the offset stays within the drawer", () => {
  assert.equal(drawerOffset(drag([[10, 400, 0], [500, 400, 100]])), width);
  assert.equal(drawerOffset(drag([[100, 400, 0], [500, 400, 100]], { open: true })), width);
  assert.equal(drawerOffset(drag([[250, 400, 0], [-200, 400, 100]], { open: true })), 0);
});

test("regrabbing a closing drawer continues from its visible position", () => {
  const grabbed = beginDrawerDrag(160, 300, 0, { open: false, width, offset: 170 });
  const moved = moveDrawerDrag(grabbed, 140, 300, 30);
  assert.equal(moved.phase, "tracking");
  assert.equal(drawerOffset(moved), 150);
});

test("holding still before release discards an earlier flick velocity", () => {
  const flick = drag([[10, 400, 0], [40, 400, 20], [110, 400, 60]]);
  assert.equal(settleDrawerDrag(flick, 60), true);
  assert.equal(settleDrawerDrag(flick, 300), false);
});
