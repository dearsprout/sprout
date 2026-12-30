import { test } from "node:test";
import assert from "node:assert/strict";
import { insertFeedPost, refreshFeedReading } from "../src/features/feed/feed-reading.ts";
const p = (id, body = id, publishedAt = "2026-12-15T00:00:00Z") => ({ id, body, publishedAt });
test("a refresh shows new publications on top and keeps the loaded tail", () => {
  const old = [p("b"), p("a"), p("tail")];
  const head = [p("new"), p("b", "edited"), p("a")];
  const visible = refreshFeedReading(old, head, new Set());
  assert.deepEqual(visible.map((post) => post.id), ["new", "b", "a", "tail"]);
  assert.equal(visible[1].body, "edited");
});
test("a pushed publication takes its place by time and replaces a known row", () => {
  const old = [p("c", "c", "2026-12-15T03:00:00Z"), p("a", "a", "2026-12-15T01:00:00Z")];
  assert.deepEqual(insertFeedPost(old, p("b", "b", "2026-12-15T02:00:00Z")).map((post) => post.id), ["c", "b", "a"]);
  assert.deepEqual(insertFeedPost(old, p("d", "d", "2026-12-15T04:00:00Z")).map((post) => post.id), ["d", "c", "a"]);
  assert.equal(insertFeedPost(old, p("a", "edited", "2026-12-15T01:00:00Z"))[1].body, "edited");
});
test("deleted publications never return through a late page", () => {
  assert.deepEqual(refreshFeedReading([p("deleted")], [p("deleted")], new Set(["deleted"])), []);
});
