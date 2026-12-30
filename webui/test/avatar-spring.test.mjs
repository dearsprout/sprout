import assert from "node:assert/strict";
import test from "node:test";
import { avatarMoveFades, boxOf, stepAvatarSpring } from "../src/features/identity/avatar-spring.ts";

test("the avatar springs onto its new place without overshooting far and comes to rest", () => {
  const position = boxOf({ left: 15, top: 40, width: 48, height: 48 });
  const velocity = { cx: 0, cy: 0, w: 0, h: 0 };
  const target = boxOf({ left: 290, top: 12, width: 56, height: 56 });
  let elapsed = 0;
  let rest = false;
  let furthest = position.cx;
  while (!rest && elapsed < 3) {
    rest = stepAvatarSpring(position, velocity, target, 1 / 60);
    furthest = Math.max(furthest, position.cx);
    elapsed += 1 / 60;
  }
  assert.ok(rest, "settles");
  assert.ok(elapsed > 0.2 && elapsed < 1.5, `settles in ${elapsed.toFixed(2)} s`);
  assert.ok(furthest - target.cx < 1, "no visible overshoot (over-damped)");
  assert.deepEqual(position, target);
});

test("far moves across the window fade instead of flying", () => {
  assert.equal(avatarMoveFades(39, 318, 1200), false, "rail to the side-by-side chat flies");
  assert.equal(avatarMoveFades(39, 639, 1200), true, "rail to the full chat fades");
  assert.equal(avatarMoveFades(459, 1020, 1200), true, "chat to the assistant panel fades");
  assert.equal(avatarMoveFades(0, 500, 1600), false, "the threshold grows with wide windows");
});
