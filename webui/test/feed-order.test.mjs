import { test } from "node:test";
import assert from "node:assert/strict";
import { placeRebuilt, rebuildOrder } from "../src/features/feed/feed-order.ts";

const post = (id, extra = {}) => ({ id, ...extra });
const ids = (list) => list.map((item) => item.id);

// Another device swaps A and B while both sit below the head: the rebuilt tail follows the new order.
test("a reorder outside the head rebuilds the loaded tail in the new order", async () => {
  const pages = { c1: { posts: [post("b"), post("x")], nextCursor: "c2" }, c2: { posts: [post("a"), post("y")], nextCursor: "c3" } };
  const asked = [];
  const result = await rebuildOrder({ posts: [post("h1"), post("h2")], nextCursor: "c1" }, 6, async (cursor) => { asked.push(cursor); return pages[cursor]; });
  assert.deepEqual(asked, ["c1", "c2"], "reads to the depth shown before, no further");
  assert.deepEqual(ids(result.posts), ["h1", "h2", "b", "x", "a", "y"]);
  assert.equal(result.nextCursor, "c3");
  assert.equal(result.reset, false);
  const old = [post("h1"), post("h2"), post("a"), post("x"), post("b"), post("y"), post("w", { temporary: true })];
  const placed = placeRebuilt(old, result.posts, new Set(["x"]), () => false);
  assert.deepEqual(ids(placed), ["h1", "h2", "b", "a", "y", "w"], "known IDs move to the new place, deleted stay out, Wire cards stay last");
});

test("a page error during the rebuild resets to the head and its cursor", async () => {
  const result = await rebuildOrder({ posts: [post("h1")], nextCursor: "c1" }, 5, async (cursor) => {
    if (cursor === "c1") return { posts: [post("b")], nextCursor: "c2" };
    throw new Error("409");
  });
  assert.deepEqual(ids(result.posts), ["h1"]);
  assert.equal(result.nextCursor, "c1");
  assert.equal(result.reset, true);
});

test("a local change newer than the head keeps its copy in the rebuilt order", () => {
  const placed = placeRebuilt([post("a", { title: "local" })], [post("a", { title: "page" })], new Set(), () => true);
  assert.equal(placed[0].title, "local");
});
