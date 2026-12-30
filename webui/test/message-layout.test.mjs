import assert from "node:assert/strict";
import { test } from "node:test";
import { createJiti } from "jiti";

const { layoutMessages, pickedChoice } = createJiti(import.meta.url)("../src/features/chat/message-layout.ts");
const stamp = { day: "今天", createdAt: "2026-12-01T08:00:00Z" };
const row = (text, extra, role = "assistant") => ({ ...stamp, message: { role, text, ...extra } });
const user = (text, extra) => row(text, extra, "user");
const layout = (...entries) => layoutMessages(entries, true, "chat", true);
const full = "20px 20px 20px 20px";
const middle = "6px 20px 20px 6px";
const photo = { id: "image", mediaType: "image/png", status: "ready" };

test("cards separate from an assistant group that covers all visible blocks across message boundaries", () => {
  const id = "a".repeat(32);
  const token = "[[widget:" + id + "]]";
  const rows = layout(
    row("之前"),
    row("", { cards: [{ kind: "app" }] }),
    row(" " + token + token + "之后", {
      cards: [{ kind: "widget", id, sessionId: "chat" }, { kind: "task" }, { kind: "goal" }, { kind: "browser_run" }],
      attachments: [photo, { id: "file" }], quickReplies: { options: [{ id: "yes", text: "好" }] },
    }),
    row("结尾"),
  );
  assert.deepEqual(rows.map(r => r.topSpacing), [0, 12, 12, 12]);
  const all = rows.flatMap(r => r.blocks);
  assert.deepEqual(all.map(b => b.kind), ["text", "app", "widget", "text", "reference", "reference", "attachment", "attachment", "replies", "browser", "text"]);
  assert.deepEqual(all.map(b => b.card), [false, true, true, false, true, true, false, true, false, true, false]);
  for (const block of all) assert.equal(block.corners.outer, full, "cards and the bubbles beside them keep full corners");
  assert.equal(all[1].corners.cover, "16px 16px 16px 16px");
  const text = layout(row("1"), row("2"), row("3"));
  assert.deepEqual(text.map(r => r.topSpacing), [0, 6, 6]);
  assert.deepEqual(text.map(r => r.blocks[0].corners.outer), ["20px 20px 20px 6px", middle, "6px 20px 20px 20px"]);
  assert.equal(layout(rows[1].entry)[0].blocks[0].corners.cover, "16px 16px 16px 16px");
});

test("a picture, a video or audio in a reply shows alone on phones and desktop; a deleted one is a card", () => {
  for (const mobile of [true, false]) {
    const cards = (item) => layoutMessages([row("画好了", { attachments: [item] })], mobile, "chat", true)[0].blocks.map(b => b.card);
    assert.deepEqual(cards(photo), [false, false]);
    assert.deepEqual(cards({ ...photo, mediaType: "video/mp4" }), [false, false]);
    assert.deepEqual(cards({ ...photo, mediaType: "audio/mpeg" }), [false, false]);
    assert.deepEqual(cards({ ...photo, status: "deleted" }), [false, true]);
  }
});

test("quotes isolate the user message but its text and photo still join on the right", () => {
  const quoted = { replyTo: { messageId: "original", title: "助理的消息" }, cards: [{ kind: "goal" }] };
  const rows = layout(user("1"), user("2", { ...quoted, attachments: [photo] }), user("3"), user("4"), user("5"),
    user("", { ...quoted, attachments: [photo] }), user("6", quoted));
  assert.deepEqual(rows.map(r => r.topSpacing), [0, 12, 12, 6, 6, 12, 12]);
  assert.deepEqual(rows[1].quotes, [{ kind: "message", id: "original", title: "助理的消息" }, { kind: "goal" }]);
  assert.deepEqual(rows.flatMap(r => r.blocks.map(b => b.corners.outer)), [
    full, "20px 20px 6px 20px", "20px 6px 20px 20px", "20px 20px 6px 20px",
    "20px 6px 6px 20px", "20px 6px 20px 20px", full, full,
  ]);
  assert.deepEqual(rows[5].blocks.map(b => b.kind), ["attachment"]);
});

test("invisible rows and rejected cards cannot leave connecting corners or gaps", () => {
  const hidden = row("  ", { cards: [{ kind: "link", url: "about:blank" }, { kind: "widget" }], quickReplies: { options: [] } });
  const only = layout(row("可见"), hidden);
  assert.equal(only.length, 1);
  assert.equal(only[0].blocks[0].corners.outer, full);
  const joined = layout(row("可见"), hidden, { ...stamp, typing: true });
  assert.equal(joined[0].joinsNext, true);
  assert.equal(joined[1].topSpacing, 6);
  assert.deepEqual(layoutMessages([row("", { attachments: [photo] })], true, undefined, false), []);
});

test("date, elapsed time, role and deletion boundaries each end a group", () => {
  for (const next of [{ ...row("明天"), day: "明天" }, { ...row("稍后"), createdAt: "2026-12-01T08:10:01Z" },
    user("用户"), row("", { deleted: true }), row("提示", {}, "system")]) {
    const rows = layout(row("1"), next, row("3"));
    assert.equal(rows[0].joinsNext, false);
    assert.equal(rows[0].blocks[0].corners.outer, full);
  }
  assert.equal(layout(row("1"), { ...row("2"), createdAt: "2026-12-01T08:10:00Z" })[0].joinsNext, true);
});

test("connection cards join the reply above, other cards stand apart, and unknown cards are kept", () => {
  const card = { kind: "connector_connect", id: "zhihu", title: "连接知乎" };
  const unknown = { kind: "future", id: "other", title: "其他" };
  const blocks = layout(row("可以在这里连接", { cards: [card, unknown] }))[0].blocks;
  assert.deepEqual(blocks.map(block => block.kind), ["text", "reference", "reference"]);
  assert.deepEqual(blocks.map(block => block.card), [false, false, true]);
  assert.equal(blocks[1].corners.outer, "6px 20px 20px 20px");
  assert.equal(blocks[2].corners.outer, full);
  assert.deepEqual(blocks[1].reference, card);
  assert.deepEqual(blocks[2].reference, unknown);
});

test("offered pictures share one bubble above the reply and remember the pick", () => {
  const offered = [1, 2].map((number) => ({ ...photo, id: "c" + number, choice: { number, title: "形象" + number } }));
  const message = { id: "offer", role: "assistant", text: "喜欢哪一张？", attachments: [...offered, { id: "file" }] };
  const [{ blocks }] = layout({ ...stamp, message });
  assert.deepEqual(blocks.map((b) => b.kind), ["choices", "text", "attachment"]);
  assert.deepEqual(blocks.map((b) => b.card), [false, false, true]);
  assert.equal(blocks[0].corners.outer, "20px 20px 20px 6px");
  const answer = (text, artifactId, id = "offer") => ({ text, replyTo: { messageId: id, artifactId } });
  assert.equal(pickedChoice(message, []), undefined);
  assert.equal(pickedChoice(message, [answer("耳朵短一点", "c1"), answer("选第 2 张", "c2", "other"), answer("选第 1 张", "c2")]), undefined);
  assert.equal(pickedChoice(message, [answer("选第 1 张", "c1"), answer("选第 2 张", "c2")]), "c2");
});
