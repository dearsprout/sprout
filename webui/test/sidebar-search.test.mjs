import { test } from "node:test";
import assert from "node:assert/strict";
import { createMessageSearch, highlightParts, searchSourceLabel } from "../src/features/sessions/message-search.ts";

function manualTimers() {
  const pending = new Map();
  let next = 0;
  return {
    timers: {
      set(run) { pending.set(++next, run); return next; },
      clear(id) { pending.delete(id); },
    },
    flush() {
      const runs = [...pending.values()];
      pending.clear();
      for (const run of runs) run();
    },
    get size() { return pending.size; },
  };
}

function controlledSearcher() {
  const requests = [];
  const searcher = (term, signal) => new Promise((resolve, reject) => requests.push({ term, signal, resolve, reject }));
  return { requests, searcher };
}

const hit = (messageId, snippet = messageId) => ({
  sessionId: "main", sessionTitle: "主聊天", sessionKind: "chat", isPrimary: true,
  messageId, role: "user", snippet, createdAt: "2026-12-01T08:00:00Z",
});
const settle = () => new Promise((resolve) => setImmediate(resolve));

test("a reply for an earlier term is dropped once the field holds a newer one", async () => {
  const clock = manualTimers();
  const { requests, searcher } = controlledSearcher();
  const search = createMessageSearch(searcher, { timers: clock.timers });

  search.setQuery("苹");
  clock.flush();
  search.setQuery("苹果");
  clock.flush();
  assert.deepEqual(requests.map((request) => request.term), ["苹", "苹果"]);
  assert.equal(requests[0].signal.aborted, true, "the replaced request is aborted");

  requests[1].resolve([hit("new")]);
  await settle();
  requests[0].resolve([hit("old")]);
  requests[0].reject(new Error("late failure"));
  await settle();

  assert.deepEqual(search.getState().hits.map((item) => item.messageId), ["new"]);
  assert.equal(search.getState().error, "");
  assert.equal(search.getState().searching, false);
});

test("typing within the debounce sends one request, and whitespace alone does not search again", () => {
  const clock = manualTimers();
  const { requests, searcher } = controlledSearcher();
  const search = createMessageSearch(searcher, { timers: clock.timers });

  for (const query of ["k", "ki", "kin", "kind"]) search.setQuery(query);
  assert.equal(clock.size, 1);
  clock.flush();
  search.setQuery("kind ");
  assert.equal(clock.size, 0);
  assert.deepEqual(requests.map((request) => request.term), ["kind"]);
  assert.equal(search.getState().query, "kind ", "the field keeps exactly what was typed");
});

test("cancel clears the field and a reply still in flight cannot bring results back", async () => {
  const clock = manualTimers();
  const { requests, searcher } = controlledSearcher();
  const search = createMessageSearch(searcher, { timers: clock.timers });

  search.setQuery("Kindle");
  clock.flush();
  search.cancel();
  requests[0].resolve([hit("m1")]);
  await settle();

  assert.deepEqual(search.getState(), { query: "", hits: [], searching: false, error: "" });
  assert.equal(requests[0].signal.aborted, true);
});

test("a failure is shown only for the term still in the field", async () => {
  const clock = manualTimers();
  const { requests, searcher } = controlledSearcher();
  const search = createMessageSearch(searcher, { timers: clock.timers });

  search.setQuery("x");
  clock.flush();
  requests[0].reject(new Error("服务暂时不可用"));
  await settle();
  assert.equal(search.getState().error, "服务暂时不可用");

  search.setQuery("xy");
  assert.equal(search.getState().error, "", "typing clears the previous failure");
});

test("hits emphasize every case-insensitive occurrence of the term", () => {
  assert.deepEqual(highlightParts("Kindle 和 kindle 比价", "KINDLE"), [
    { text: "Kindle", match: true },
    { text: " 和 ", match: false },
    { text: "kindle", match: true },
    { text: " 比价", match: false },
  ]);
  assert.deepEqual(highlightParts("没有命中", "苹果"), [{ text: "没有命中", match: false }]);
});

test("the source reads day and place, and only the primary chat is called 主聊天", () => {
  const now = new Date(2026, 11, 2, 10, 0);
  const at = (day, hour) => new Date(2026, 11, day, hour).toISOString();
  assert.equal(searchSourceLabel({ createdAt: at(2, 9), isPrimary: true, sessionTitle: "Main" }, now), "今天 · 主聊天");
  assert.equal(searchSourceLabel({ createdAt: at(1, 23), isPrimary: false, sessionTitle: "旅行旁聊" }, now), "昨天 · 旅行旁聊");
  assert.equal(searchSourceLabel({ createdAt: at(1, 0), isPrimary: false, sessionTitle: "另一个旁聊" }, now), "昨天 · 另一个旁聊");
  assert.equal(searchSourceLabel({ createdAt: new Date(2026, 10, 30, 12).toISOString(), isPrimary: false, sessionTitle: "应用" }, now), "11月30日 · 应用");
});
