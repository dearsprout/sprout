import { test } from "node:test";
import assert from "node:assert/strict";
import { readFeedWireV2, wireNotice } from "../src/features/feed/feed-wire.ts";
import { pickReaction, positiveReaction, reactionLabel, tapReaction } from "../src/features/feed/feed-reaction.ts";

function ndjson(lines, type = "application/x-ndjson") {
  return new Response(lines.map((line) => typeof line === "string" ? line : JSON.stringify(line)).join("\n"), { headers: { "Content-Type": type } });
}
const unit = (id) => ({ id, origin: "generated", title: `t-${id}`, body: "b", publishedAt: "2026-12-03T00:00:00Z", reaction: null, discussions: 0, temporary: true });

test("v2 skips heartbeats, resumes after the committed sequence and never repeats a card", async () => {
  const cursor = { afterSeq: 0, received: new Set() };
  const shown = [];
  const first = await readFeedWireV2(ndjson([{ status: "running" }, { seq: 1, unit: unit("a") }, {}, { seq: 2, unit: unit("b") }]), cursor, (post) => shown.push(post.id));
  assert.equal(first, undefined, "a stream that ends before done asks for a reconnect");
  assert.equal(cursor.afterSeq, 2);
  const second = await readFeedWireV2(ndjson([{ status: "running" }, { seq: 2, unit: unit("b") }, { seq: 3, unit: unit("c") }, { seq: 4, done: true, units: 3, reason: "complete" }]), cursor, (post) => shown.push(post.id));
  assert.deepEqual(second, { kind: "done", units: 3, reason: "complete" });
  assert.deepEqual(shown, ["a", "b", "c"]);
  assert.equal(cursor.afterSeq, 4);
});

test("v2 dedupes a replayed unit ID under a new sequence and reports busy only before any card", async () => {
  const cursor = { afterSeq: 0, received: new Set() };
  const shown = [];
  const result = await readFeedWireV2(ndjson([{ seq: 1, unit: unit("a") }, { seq: 2, unit: { ...unit("a"), temporary: undefined } }, { status: "busy" }, { done: true, reason: "quiet" }]), cursor, (post) => shown.push(post.id));
  assert.deepEqual(shown, ["a"]);
  assert.deepEqual(result, { kind: "done", units: 1, reason: "quiet" });
  const idle = { afterSeq: 0, received: new Set() };
  assert.deepEqual(await readFeedWireV2(ndjson([{ status: "busy" }]), idle, () => {}), { kind: "busy" });
});

test("v2 rejects units without a sequence, bad sequences and the wrong media type", async () => {
  const cursor = () => ({ afterSeq: 0, received: new Set() });
  await assert.rejects(readFeedWireV2(ndjson([{ unit: unit("a") }]), cursor(), () => {}));
  await assert.rejects(readFeedWireV2(ndjson([{ seq: -1, unit: unit("a") }]), cursor(), () => {}));
  await assert.rejects(readFeedWireV2(ndjson([{ seq: 1, unit: { ...unit("a"), reaction: "wow" } }]), cursor(), () => {}));
  await assert.rejects(readFeedWireV2(ndjson([{ done: true }], "application/json"), cursor(), () => {}));
});

test("finished batches are worded by reason and keep partial results", () => {
  assert.equal(wireNotice({ kind: "done", units: 0, reason: "quiet" }), "本轮没有更多动态。");
  assert.equal(wireNotice({ kind: "done", units: 2, reason: "complete" }), undefined);
  assert.equal(wireNotice({ kind: "done", units: 1, reason: "model_timeout" }), "本轮加载中断，已保留收到的动态。");
  assert.equal(wireNotice({ kind: "done", units: 0, reason: "source_unavailable" }), "暂时没有可用来源。");
});

test("reactions keep Love, Like, Dislike and Clear distinct", () => {
  assert.equal(positiveReaction("love"), true);
  assert.equal(positiveReaction("like"), true);
  assert.equal(positiveReaction("dislike"), false, "dislike never draws the red heart");
  assert.equal(positiveReaction(null), false);
  assert.equal(tapReaction(null), "like");
  assert.equal(tapReaction("dislike"), null, "a tap clears dislike instead of turning it into like");
  assert.equal(tapReaction("love"), null);
  assert.equal(pickReaction("like", "love"), "love");
  assert.equal(pickReaction("dislike", "dislike"), undefined, "picking the current value sends nothing");
  assert.equal(pickReaction("love", null), null);
  assert.equal(pickReaction(null, null), undefined);
  assert.match(reactionLabel("dislike"), /不喜欢/);
  assert.equal(reactionLabel(null), "喜欢");
});

test("a stalled v2 stream fails after the idle limit so the caller reconnects", async () => {
  const stalled = new Response(new ReadableStream({ start(c) { c.enqueue(new TextEncoder().encode("{\"status\":\"running\"}\n")); } }), { headers: { "Content-Type": "application/x-ndjson" } });
  await assert.rejects(readFeedWireV2(stalled, { afterSeq: 0, received: new Set() }, () => {}, 50), /无响应/);
});
