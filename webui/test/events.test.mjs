import { test } from "node:test";
import assert from "node:assert/strict";
import { api, observeAppPreview, streamConversationEvents, streamEventsFor, streamIdentity } from "../src/client/api.ts";

test("event stream preserves its cursor across duplicate, invalid and completion frames", () => {
  const original = globalThis.EventSource;
  let source;
  globalThis.EventSource = class extends EventTarget {
    constructor(url) {
      super();
      this.url = url;
      this.closed = false;
      source = this;
    }
    close() {
      this.closed = true;
    }
  };
  try {
    const seen = [];
    const connections = [];
    const close = streamEventsFor("app/slash", 10, (event) => seen.push(event), (connected) => connections.push(connected));
    assert.equal(source.url, "/api/v1/sessions/app%2Fslash/events?afterSeq=10");
    source.onopen();
    const emit = (payload) => source.dispatchEvent(new MessageEvent("message", { data: payload }));
    emit("");
    emit(JSON.stringify({ seq: 10, type: "work.queued" }));
    emit(JSON.stringify({ seq: 11, type: "work.queued", workId: "work" }));
    emit(JSON.stringify({ seq: 12, type: "work.running", workId: "work" }));
    emit(JSON.stringify({ seq: 12, type: "work.running", workId: "work" }));
    source.onerror();
    source.onopen();
    emit(JSON.stringify({ seq: 13, type: "work.completed", workId: "work" }));
    emit(JSON.stringify({ seq: 14, type: "message.created", data: { id: "msg1", seq: 101, role: "assistant", text: "你好", createdAt: "2026-12-07T06:00:00Z", voice: { callId: "call1", status: "streaming", revision: 1 } } }));
    emit(JSON.stringify({ seq: 15, type: "message.updated", data: { id: "msg1", seq: 101, role: "assistant", text: "你好呀", createdAt: "2026-12-07T06:00:00Z", voice: { callId: "call1", status: "completed", revision: 2 } } }));
    emit(JSON.stringify({ seq: 16, type: "message.deleted", data: { messageId: "msg1" } }));
    assert.deepEqual(seen.map(({ seq, type }) => [seq, type]), [[11, "work.queued"], [12, "work.running"], [13, "work.completed"], [14, "message.created"], [15, "message.updated"], [16, "message.deleted"]]);
    assert.deepEqual(connections, [true, false, true]);
    close();
    assert.equal(source.closed, true);
  } finally {
    globalThis.EventSource = original;
  }
});

test("identity changes use the named stream and ignore malformed snapshots", () => {
  const original = globalThis.EventSource;
  let source;
  globalThis.EventSource = class extends EventTarget {
    constructor(url) {
      super();
      this.url = url;
      source = this;
    }
    close() {
      this.closed = true;
    }
  };
  try {
    const seen = [];
    let refreshed = 0;
    const close = streamIdentity((state) => seen.push(state), () => refreshed++);
    assert.equal(source.url, "/api/v1/assistant/identity/events");
    source.onopen();
    function emit(value) {
      source.dispatchEvent(new MessageEvent("identity.updated", { data: value }));
    }
    emit("invalid");
    emit(JSON.stringify({ name: "Missing avatar" }));
    emit(JSON.stringify({ name: "Sprout", avatar: { image: "/api/v1/assistant/avatar/image", revision: 2 } }));
    assert.equal(refreshed, 1);
    assert.deepEqual(seen.map(({ avatar }) => avatar.revision), [2]);
    close();
    assert.equal(source.closed, true);
  } finally {
    globalThis.EventSource = original;
  }
});

test("app cards share the chat stream, filter by app and revalidate the retained image", async (t) => {
  const original = globalThis.EventSource;
  let source;
  globalThis.EventSource = class extends EventTarget {
    constructor() { super(); source = this; }
    close() {}
  };
  t.after(() => { globalThis.EventSource = original; });
  const close = streamConversationEvents("chat", 0, () => {}, () => {});
  t.after(close);
  let refreshes = 0;
  const stop = observeAppPreview("chat", "abc", () => { refreshes++; });
  const send = (seq, appId) => source.dispatchEvent(new MessageEvent("message", {
    data: JSON.stringify({ seq, type: "app.updated", data: { appId, previewReady: true } }),
  }));
  source.onopen();
  send(1, "xyz");
  assert.equal(refreshes, 0);
  send(2, "abc");
  send(2, "abc");
  assert.equal(refreshes, 1);
  source.onerror();
  source.onopen();
  stop();
  send(3, "abc");
  assert.equal(refreshes, 2);

  const signal = new AbortController().signal;
  const fetch = t.mock.method(globalThis, "fetch", async (url, init) => {
    if (String(url).endsWith("&layout=phone")) return new Response("phone", { headers: { "Content-Type": "image/png" } });
    assert.equal(url, "/api/v1/apps/abc/_preview/thumbnail?theme=dark");
    const tag = new Headers(init.headers).get("If-None-Match");
    if (tag) {
      assert.equal(tag, '"card"');
      return new Response(null, { status: 304 });
    }
    return new Response("image", { headers: { "Content-Type": "image/png", ETag: '"card"' } });
  });
  const first = await api.appPreview("abc", true, signal);
  assert.equal(first.etag, '"card"');
  assert.equal(await api.appPreview("abc", true, signal, first.etag), null);
  assert.equal(await (await api.appPreview("abc", true, signal, undefined, true)).blob.text(), "phone");
  assert.equal(fetch.mock.callCount(), 3);
});
