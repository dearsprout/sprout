import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { createJiti } from "jiti";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";

const load = createJiti(import.meta.url, {
  alias: { "@": fileURLToPath(new URL("../src", import.meta.url)) },
  jsx: { runtime: "automatic" },
});
const { UserReferences, referenceAction, userBubbleWidth } = load("../src/features/chat/user-references.tsx");
const { layoutMessages } = load("../src/features/chat/message-layout.ts");
const props = { assistant: "小芽", mobile: true, onOpen() {}, onOpenApp() {}, keepComposerFocus() {} };
const render = (...cards) => draw({ cards });
const draw = (content) => {
  const [{ quotes }] = layoutMessages([{ message: { role: "user", text: "回复", ...content } }], true, "chat", true);
  return quotes.length ? renderToStaticMarkup(React.createElement(UserReferences, { ...props, references: quotes })) : "";
};

test("message quotes identify the sender and keep only the quoted text in the button", () => {
  for (const [title, name] of [["助理的消息", "小芽"], ["你的消息", "你自己"]]) {
    const html = draw({ replyTo: { messageId: "original", title, summary: "收到" } });
    assert.ok(html.includes(userBubbleWidth(true)));
    assert.ok(html.includes(`aria-label="查看原消息：${title}"`));
    assert.ok(html.includes(`你回复了${name}`));
    assert.match(html, /data-glyph="reply".*<button/);
    const button = html.match(/<button.*?<\/button>/)[0];
    assert.equal(button.replace(/<[^>]*>/g, ""), "收到");
    assert.doesNotMatch(button, /<svg|<img/);
    assert.match(button, /w-fit.*pb-\[22px\]/);
  }
});

test("only the last quote adds overlap padding and iconless or inaccessible cards remain readable", (t) => {
  t.mock.method(React, "useSyncExternalStore", (_, snapshot) => snapshot());
  const html = render(
    { kind: "idea", id: "idea", title: "练习", summary: "打开书", iconName: "open_book" },
    { kind: "feed_post", id: "post", title: "新闻" },
    { kind: "app", id: "app", title: "书房" },
    { kind: "goal", id: "goal", title: "写作", sessionId: "chat", summary: "练习写作" },
  );
  assert.match(html, /aria-label="消息引用".*-mb-3/);
  assert.equal(html.match(/max-w-\[240px\]/g).length, 4);
  assert.equal(html.match(/line-clamp-2/g).length, 6);
  assert.equal(html.match(/pb-6/g).length, 1);
  assert.equal(html.match(/pb-3/g).length, 3);
  assert.match(html, /size-9.*\/api\/v1\/icons\/open_book/);
  assert.match(html, /data-glyph="tab.feed"/);
  assert.match(html, /data-glyph="folder"/);
  assert.match(html, /aria-label="打开应用 书房"/);
  assert.match(html, /aria-label="打开目标 写作".*data-keep-composer-focused/);
  const unavailable = render({ kind: "goal", id: "goal", title: "写作" });
  assert.match(unavailable, /原目标不可查看/);
  assert.doesNotMatch(unavailable, /<button/);
});

test("reference actions keep the original targets and links expose only safe origins", () => {
  const tapped = [];
  for (const kind of ["idea", "feed_post", "app", "goal", "task", "browser_run"]) {
    const ref = { kind, id: "id", title: "标题", sessionId: "session" };
    referenceAction(ref, item => tapped.push(item.kind), id => tapped.push(id))?.click();
  }
  assert.deepEqual(tapped, ["idea", "feed_post", "id", "goal", "task", "browser_run"]);
  const link = { kind: "link", id: "link", title: "original" };
  assert.equal(render({ ...link, url: "https://name:password@example.test" }), "");
  assert.equal(render({ ...link, url: "javascript:alert(1)" }), "");
  const origin = render({ ...link, url: "https://example.test/private" });
  assert.match(origin, /https:\/\/example.test/);
  assert.doesNotMatch(origin, /private/);
});
