import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { createJiti } from "jiti";

const load = createJiti(import.meta.url, {
  alias: { "@": fileURLToPath(new URL("../src", import.meta.url)) },
  jsx: { runtime: "automatic" },
});
const { chatSource } = load("../src/features/activity/chat-source.ts");
const { applyUpdate, recordFromUpdate } = load("../src/features/activity/activity-api.ts");
const { appendApprovals } = load("../src/features/approvals/approvals.tsx");
const { streamPanel } = load("../src/client/api.ts");

test("a panel record names its chat", () => {
  assert.equal(chatSource("chat", "嘟嘟"), "主聊天");
  assert.equal(chatSource("side_chat", "周末计划"), "旁聊：周末计划");
  assert.equal(chatSource("side_chat", ""), "旁聊");
  assert.equal(chatSource("app", "番茄工作法"), "应用：番茄工作法");
});

test("an activity from the stream keeps its chat and follows its new title", () => {
  const thread = { id: "a", name: "查资料", status: "running", createdAt: "2026-12-26T08:00:00Z" };
  const update = { seq: 5, sessionId: "s1", sessionTitle: "旧名", sessionKind: "side_chat", activityId: "a", thread, sections: [],
    actionCount: 0, actionsUpdate: [], actionsRemoved: [], actionsBaseSeq: 0 };
  const record = recordFromUpdate(update);
  assert.deepEqual([record.sessionId, record.sessionTitle, record.sessionKind], ["s1", "旧名", "side_chat"]);
  assert.equal(applyUpdate(record, { ...update, seq: 6, sessionTitle: "新名" }).sessionTitle, "新名");
});

test("an older page of approvals goes below without repeats and brings the waiting ones whole", () => {
  const item = (id) => ({ id });
  const list = appendApprovals({ seq: 9, pending: [item("p1")], recent: [item("r3"), item("r2")], nextCursor: "c1" },
    { seq: 12, pending: [item("p1"), item("p2")], recent: [item("r2"), item("r1")] });
  assert.deepEqual(list, { seq: 9, pending: [item("p1"), item("p2")], recent: [item("r3"), item("r2"), item("r1")], nextCursor: undefined });
});

test("the panel stream reads every chat and passes only readable frames", () => {
  const listeners = {};
  let url;
  globalThis.EventSource = class { constructor(value) { url = value; } addEventListener(kind, fn) { listeners[kind] = fn; } close() {} };
  const seen = [];
  streamPanel(40, (event) => seen.push([event.kind, event.seq, event.sessionId]), () => {});
  assert.match(url, /\/activity\/events\?afterSeq=40$/);
  listeners["approval.updated"]({ data: '{"seq":41,"kind":"approval.updated","sessionId":"s1","approvalId":"p1"}' });
  listeners["session.deleted"]({ data: '{"seq":43,"sessionId":"s2"}' });
  listeners["browser.updated"]({ data: "not json" });
  assert.deepEqual(seen, [["approval.updated", 41, "s1"], ["session.deleted", 43, "s2"]]);
  delete globalThis.EventSource;
});
