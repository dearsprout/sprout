import { test } from "node:test";
import assert from "node:assert/strict";
import { avatarMotionLoops, avatarMotionState, avatarStillURLs, avatarVideoURL } from "../src/features/identity/avatar-motion.ts";

const origin = "https://sprout.test";
const media = (state, appearance = "light", part = "video") =>
  `/api/v1/assistant/avatar/media?appearance=${appearance}&asset=status.${state}&part=${part}&revision=3`;
const states = ["idle", "working", "waking", "making_something", "milestone_level_up"];
const factory = {
  activeStem: "sprout",
  revision: 3,
  image: "/api/v1/assistant/avatar/image?appearance=light&revision=3",
  darkmodeImage: "/api/v1/assistant/avatar/image?appearance=dark&revision=3",
  variants: { working: { revision: 3, image: "/api/v1/assistant/avatar/working/image?appearance=light&revision=3", darkmodeImage: "/api/v1/assistant/avatar/working/image?appearance=dark&revision=3" } },
  videoVariants: Object.fromEntries(states.map((state) => [state, media(state)])),
  darkmodeVideoVariants: Object.fromEntries(states.map((state) => [state, media(state, "dark")])),
  videoStartFrames: Object.fromEntries(states.map((state) => [state, media(state, "light", "still")])),
};

test("assistant status maps onto every avatar state", () => {
  assert.equal(avatarMotionState(undefined), "idle");
  assert.equal(avatarMotionState("online"), "idle");
  assert.equal(avatarMotionState("awaiting_approval"), "waking");
  assert.equal(avatarMotionState("working"), "working");
  assert.equal(avatarMotionState("responding", "feed"), "working");
  assert.equal(avatarMotionState("working", "app_task"), "making_something");
  assert.equal(avatarMotionLoops("milestone_level_up"), false);
  assert.ok(states.filter((state) => state !== "milestone_level_up").every(avatarMotionLoops));
});

test("videos follow the plate appearance and the identity URLs", () => {
  for (const state of states) {
    assert.equal(avatarVideoURL(factory, state, false, origin), origin + media(state));
    assert.equal(avatarVideoURL(factory, state, true, origin), origin + media(state, "dark"));
  }
  const lightOnly = { ...factory, darkmodeVideoVariants: {} };
  assert.equal(avatarVideoURL(lightOnly, "working", true, origin), origin + media("working"));
  // A custom image without videos plays nothing; a foreign or non-media URL is never used.
  assert.equal(avatarVideoURL({ revision: 4, image: "/api/v1/assistant/avatar/image" }, "idle", false, origin), undefined);
  assert.equal(avatarVideoURL({ revision: 1, videoVariants: { idle: "https://elsewhere.test/api/v1/assistant/avatar/media" } }, "idle", false, origin), undefined);
  assert.equal(avatarVideoURL({ revision: 1, videoVariants: { idle: "/api/v1/files/x.mp4" } }, "idle", false, origin), undefined);
});

test("stills prefer the state frame, then working images, then the main image", () => {
  const [first, second] = avatarStillURLs(factory, "waking", true, origin);
  assert.equal(new URL(first).searchParams.get("appearance"), "dark");
  assert.equal(new URL(first).searchParams.get("asset"), "status.waking");
  assert.equal(second, origin + media("waking", "light", "still"));
  assert.deepEqual(avatarStillURLs(factory, "working", false, origin),
    [origin + factory.variants.working.image, origin + factory.image]);
  assert.deepEqual(avatarStillURLs(factory, "idle", true, origin),
    [origin + factory.darkmodeImage, origin + factory.videoStartFrames.idle, origin + factory.image]);
  assert.deepEqual(avatarStillURLs({ revision: 2, image: "/api/v1/assistant/avatar/image" }, "making_something", false, origin),
    [origin + "/api/v1/assistant/avatar/image?revision=2"]);
  assert.deepEqual(avatarStillURLs(undefined, "idle", false, origin), []);
});
