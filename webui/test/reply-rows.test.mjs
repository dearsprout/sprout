import assert from "node:assert/strict";
import { test } from "node:test";
import { answerRow, answersRead, liveReplies, nextReplyRow, noReplyRows } from "../src/features/chat/reply-rows.ts";

test("typing dots and the stored message of a reply share one row", () => {
  const row = nextReplyRow(noReplyRows, "turn");
  const live = (state, active, waiting, stored = []) => liveReplies(state, active, waiting, new Set(stored));
  assert.deepEqual(live(noReplyRows, ["turn"], "turn"), [row]);
  assert.deepEqual(live(noReplyRows, ["turn"], undefined), [], "no dots while an approval waits");

  const answered = answerRow(noReplyRows, "message", "turn");
  assert.equal(answered.rows.message, row);
  assert.equal(answerRow(answered, "message", "turn"), answered);
  // The turn is over and its message is still being read: the row stays.
  assert.deepEqual(live(answered, [], undefined), [row]);
  // Read: the stored message has the row, and a turn that goes on starts another one.
  assert.deepEqual(live(answered, [], undefined, [row]), []);
  assert.notEqual(nextReplyRow(answered, "turn"), row);
  assert.deepEqual(live(answered, ["turn"], "turn", [row]), [nextReplyRow(answered, "turn")]);

  const again = answerRow(answered, "second", "turn");
  assert.deepEqual(answersRead(answered, answered.unread).unread, {});
  assert.deepEqual(answersRead(again, answered.unread).unread, again.unread, "a reply that arrived during the read stays");
});
