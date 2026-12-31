import { test } from "node:test";
import assert from "node:assert/strict";
import { parseEventMessage, anchorHistory, displayedHistory, mergeSnapshotWithLive, redactMessages, replayStart, updateAnchored } from "../src/features/chat/anchored-history.ts";

const message = (seq, extra = {}) => ({ id: `m${seq}`, seq, role: seq % 2 ? "user" : "assistant", text: `#${seq}`, createdAt: "2026-12-01T08:00:00Z", ...extra });
test("live delivery actions survive event parsing without enabling old messages", () => {
  assert.equal(parseEventMessage(message(2, { text: "", deliveryPart: true, cards: [{ kind: "app" }] })).deliveryPart, true);
  assert.equal(parseEventMessage(message(4)).deliveryPart, undefined);
});

const range = (from, to) => Array.from({ length: to - from + 1 }, (_, index) => message(from + index));
const ids = (messages) => messages.map((item) => item.seq);

test("a deletion receipt redacts an old historical snapshot and any late reread", () => {
  const old = [message(5, { text: "removed body", attachments: [{ id: "asset" }], replyTo: { messageId: "m4" }, cards: [{ id: "ref" }] })];
  const anchor = anchorHistory("main", "m5", range(1050, 1105), old);
  for (const snapshot of [displayedHistory(range(1050, 1105), anchor), old]) {
    const [removed] = redactMessages(snapshot, new Set(["m5"]));
    assert.equal(removed.deleted, true);
    assert.equal(removed.text, "");
    assert.equal(removed.attachments, undefined);
    assert.equal(removed.replyTo, undefined);
    assert.equal(removed.cards, undefined);
  }
});

test("a window that overlaps the latest messages joins them into one transcript", () => {
  const latest = range(1050, 1105);
  const anchor = anchorHistory("side", "m1030", latest, range(1005, 1055).reverse());
  assert.equal(anchor.contiguous, true);
  assert.deepEqual(ids(displayedHistory(latest, anchor)), ids(range(1005, 1105)));
});

test("a window far from the latest messages is shown alone, never as a continuous history", () => {
  const latest = range(1056, 1105);
  const anchor = anchorHistory("side", "m5", latest, range(0, 30));
  assert.equal(anchor.contiguous, false);
  assert.deepEqual(ids(displayedHistory(latest, anchor)), ids(range(0, 30)));
  assert.deepEqual(ids(displayedHistory(latest, undefined)), ids(latest), "returning to the latest drops the window");
});

test("the latest read wins over the window for messages in both", () => {
  const latest = [message(10, { deleted: true, text: "" }), message(11)];
  const anchor = anchorHistory("main", "m9", latest, [message(8), message(9), message(10, { text: "before deletion" })]);
  const shown = displayedHistory(latest, anchor);
  assert.deepEqual(ids(shown), [8, 9, 10, 11]);
  assert.equal(shown[2].deleted, true);
});

test("a window without the target is not anchored", () => {
  assert.equal(anchorHistory("main", "m99", range(1, 5), range(1, 5)), undefined);
});

test("a later refresh keeps the joined window while it still overlaps", () => {
  const anchor = anchorHistory("main", "m40", range(50, 100), range(20, 60));
  const refreshed = [...range(52, 100), message(101)];
  assert.deepEqual(ids(displayedHistory(refreshed, anchor)), ids(range(20, 101)));
});

test("reactions applied locally reach the anchored copy", () => {
  const anchor = anchorHistory("main", "m3", range(50, 60), range(1, 5));
  const updated = updateAnchored(anchor, (item) => item.id === "m3" ? { ...item, reactions: [{ actor: "user", emoji: "👍" }] } : item);
  assert.deepEqual(displayedHistory(range(50, 60), updated)[2].reactions, [{ actor: "user", emoji: "👍" }]);
  assert.equal(updateAnchored(undefined, (item) => item), undefined);
});

test("a repeated history read changes nothing that is shown", () => {
  const shown = range(1, 6);
  assert.equal(mergeSnapshotWithLive(shown, range(1, 6), new Set()), shown);
  const next = mergeSnapshotWithLive(shown, [...range(1, 5), message(6, { text: "edited" })], new Set());
  assert.equal(next[0], shown[0]);
  assert.equal(next[5].text, "edited");
});

test("the event stream starts just before the third user message from the end", () => {
  assert.equal(replayStart(range(1, 20)), 14);
  assert.equal(replayStart(range(1, 3)), 0);
  assert.equal(replayStart([]), 0);
  assert.equal(replayStart(Array.from({ length: 200 }, (_, index) => message(1000 + index * 2))), 999);
});
