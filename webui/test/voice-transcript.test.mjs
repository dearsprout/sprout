import { test } from "node:test";
import assert from "node:assert/strict";
import {
  mergeMessagesBySeq,
  mergeSnapshotWithLive,
  parseEventMessage,
  redactMessages,
  upsertVoiceTranscript,
} from "../src/features/chat/anchored-history.ts";

function msg(overrides) {
  return {
    id: "m1",
    seq: 10,
    role: "assistant",
    text: "",
    createdAt: "2026-12-07T06:00:00Z",
    inherited: false,
    ...overrides,
  };
}

test("an event carries a full Message object; JSON strings and malformed fields are rejected", () => {
  const valid = parseEventMessage({
    id: "msg1",
    seq: 101,
    role: "assistant",
    text: "今天可以……",
    createdAt: "2026-12-07T06:00:00Z",
    inherited: false,
    voice: { callId: "call1", status: "streaming", revision: 2 },
  });
  assert.deepEqual(valid, {
    id: "msg1",
    seq: 101,
    role: "assistant",
    text: "今天可以……",
    createdAt: "2026-12-07T06:00:00Z",
    inherited: false,
    voice: { callId: "call1", status: "streaming", revision: 2 },
  });

  // Contract: data is an object, never a JSON string.
  assert.equal(parseEventMessage(JSON.stringify(valid)), undefined);
  assert.equal(parseEventMessage({ ...valid, voice: { callId: "call1", status: "streaming", revision: -1 } }), undefined);
  const plain = { id: "msg1", seq: 101, role: "assistant", text: "hi", createdAt: "2026-12-07T06:00:00Z", inherited: false,
    replyTo: { messageId: "m0", title: "你的消息" }, cards: [{ kind: "task", id: "t", title: "任务" }] };
  assert.deepEqual(parseEventMessage(plain), plain);
});

test("upsertVoiceTranscript merges a plain first message with its transcript, replaces full text in place, and ignores stale revisions", () => {
  const deleted = new Set();
  // Initial ordinary message followed by a transcript with the same ID: no duplicate bubble.
  let list = [
    msg({ id: "u1", seq: 100, role: "user", text: "你好呀。", voice: { callId: "call1", status: "completed", revision: 1 } }),
    msg({ id: "a1", seq: 101, role: "assistant", text: "你" }),
    msg({ id: "bg1", seq: 102, role: "assistant", text: "你好，这是后台任务结果。" }),
  ];

  // Attach voice metadata and update text in place without moving seq 101 behind seq 102.
  list = upsertVoiceTranscript(list, msg({
    id: "a1",
    seq: 101,
    role: "assistant",
    text: "你好，我正在",
    voice: { callId: "call1", status: "streaming", revision: 1 },
  }), deleted);
  assert.deepEqual(list.map((m) => m.id), ["u1", "a1", "bg1"]);
  assert.equal(list[1].text, "你好，我正在");
  assert.equal(list[1].voice?.revision, 1);

  // Higher revision replaces full text (never appends) and keeps original seq order.
  list = upsertVoiceTranscript(list, msg({
    id: "a1",
    seq: 999, // even if an event carried a different seq, original seq is preserved
    role: "assistant",
    text: "你好，我正在帮你查一下。",
    voice: { callId: "call1", status: "streaming", revision: 2 },
  }), deleted);
  assert.deepEqual(list.map((m) => [m.id, m.seq]), [["u1", 100], ["a1", 101], ["bg1", 102]]);
  assert.equal(list[1].text, "你好，我正在帮你查一下。");

  // Duplicate and stale revisions do not roll back text or status.
  const sameRef = upsertVoiceTranscript(list, msg({
    id: "a1",
    seq: 101,
    role: "assistant",
    text: "旧文本",
    voice: { callId: "call1", status: "streaming", revision: 2 },
  }), deleted);
  assert.equal(sameRef, list);

  const staleRef = upsertVoiceTranscript(list, msg({
    id: "a1",
    seq: 101,
    role: "assistant",
    text: "更旧文本",
    voice: { callId: "call1", status: "streaming", revision: 1 },
  }), deleted);
  assert.equal(staleRef, list);

  // Interrupted status keeps full received text untouched.
  list = upsertVoiceTranscript(list, msg({
    id: "a1",
    seq: 101,
    role: "assistant",
    text: "你好，我正在帮你查一下。",
    voice: { callId: "call1", status: "interrupted", revision: 3 },
  }), deleted);
  assert.equal(list[1].voice?.status, "interrupted");
  assert.equal(list[1].text, "你好，我正在帮你查一下。");
});

test("distinct normal message with identical text to a voice transcript stays separate", () => {
  const deleted = new Set();
  const voiceMsg = msg({
    id: "v1",
    seq: 10,
    role: "assistant",
    text: "已经完成。",
    voice: { callId: "call1", status: "completed", revision: 1 },
  });
  const taskResult = msg({
    id: "t1",
    seq: 11,
    role: "assistant",
    text: "已经完成。",
  });
  const list = upsertVoiceTranscript([taskResult], voiceMsg, deleted);
  assert.deepEqual(list.map((m) => m.id), ["v1", "t1"]);
});

test("stale GET /messages snapshot never rolls back higher voice.revision or flashes away newer in-flight voice tail", () => {
  const deleted = new Set();
  const live = [
    msg({ id: "u1", seq: 10, role: "user", text: "帮我查天气", voice: { callId: "c1", status: "completed", revision: 1 } }),
    msg({ id: "a1", seq: 11, role: "assistant", text: "今天晴转多云，最高 24 度。", voice: { callId: "c1", status: "streaming", revision: 4 } }),
    msg({ id: "a2", seq: 12, role: "assistant", text: "刚刚收到", voice: { callId: "c1", status: "streaming", revision: 1 } }),
  ];

  // Stale HTTP read started before a1 rev 4 and a2 arrived: returns a1 without voice and omits a2.
  const staleSnapshot = [
    msg({ id: "u1", seq: 10, role: "user", text: "帮我查天气" }),
    msg({ id: "a1", seq: 11, role: "assistant", text: "今天", reactions: [{ actor: "user", emoji: "👍" }] }),
  ];

  const mergedInFlight = mergeSnapshotWithLive(live, staleSnapshot, deleted, true);
  assert.deepEqual(mergedInFlight.map((m) => m.id), ["u1", "a1", "a2"]);
  assert.equal(mergedInFlight[1].text, "今天晴转多云，最高 24 度。");
  assert.equal(mergedInFlight[1].voice?.revision, 4);
  assert.deepEqual(mergedInFlight[1].reactions, [{ actor: "user", emoji: "👍" }]);

  // Reconnect GET with a newer server revision advances cleanly.
  const newerSnapshot = [
    msg({ id: "u1", seq: 10, role: "user", text: "帮我查天气", voice: { callId: "c1", status: "completed", revision: 1 } }),
    msg({ id: "a1", seq: 11, role: "assistant", text: "今天晴转多云，最高 24 度，适合出门。", voice: { callId: "c1", status: "completed", revision: 5 } }),
  ];
  const mergedReconnect = mergeSnapshotWithLive(live, newerSnapshot, deleted, false);
  assert.deepEqual(mergedReconnect.map((m) => m.id), ["u1", "a1"]);
  assert.equal(mergedReconnect[1].voice?.status, "completed");
  assert.equal(mergedReconnect[1].voice?.revision, 5);
});

test("deleted voice messages never resurrect on a late transcript or older page merge", () => {
  const deleted = new Set(["u1"]);
  const initial = redactMessages([
    msg({ id: "u1", seq: 10, role: "user", text: "删除前", voice: { callId: "c1", status: "interrupted", revision: 1 } }),
  ], deleted);
  assert.equal(initial[0].deleted, true);
  assert.equal(initial[0].text, "");
  assert.equal(initial[0].voice, undefined);

  const afterLate = upsertVoiceTranscript(initial, msg({
    id: "u1",
    seq: 10,
    role: "user",
    text: "迟到的高版本",
    voice: { callId: "c1", status: "completed", revision: 9 },
  }), deleted);
  assert.equal(afterLate[0].deleted, true);
  assert.equal(afterLate[0].text, "");
  assert.equal(afterLate[0].voice, undefined);

  // Absent message ID in deleted set is not inserted either.
  const afterMissing = upsertVoiceTranscript([], msg({
    id: "u1",
    seq: 10,
    role: "user",
    text: "试图复活",
    voice: { callId: "c1", status: "completed", revision: 10 },
  }), deleted);
  assert.equal(afterMissing.length, 0);

  // mergeMessagesBySeq also preserves deletion and higher voice revision.
  const merged = mergeMessagesBySeq(
    [msg({ id: "u1", seq: 10, role: "user", text: "旧页", voice: { callId: "c1", status: "completed", revision: 2 } })],
    initial,
  );
  assert.equal(merged[0].deleted, true);
  assert.equal(merged[0].voice, undefined);
});

test("upsertVoiceTranscript skips replayed transcripts older than loaded tail when allowInsertBelowOldest is false", () => {
  const tail = [
    msg({ id: "m50", seq: 50, role: "user", text: "最近消息" }),
    msg({ id: "m51", seq: 51, role: "assistant", text: "最近回复" }),
  ];
  const next = upsertVoiceTranscript(tail, msg({
    id: "m5",
    seq: 5,
    role: "assistant",
    text: "更早通话",
    voice: { callId: "old", status: "completed", revision: 1 },
  }), new Set(), { allowInsertBelowOldest: false });
  assert.equal(next, tail);
});
