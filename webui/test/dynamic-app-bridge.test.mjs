import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerHooks } from "node:module";
import { test } from "node:test";
import { runInNewContext } from "node:vm";

const apiModule = new URL("../src/features/apps/dynamic-app-api.ts", import.meta.url).href;
const imports = {
  "@/client/api": new URL("../src/client/api.ts", import.meta.url).href,
  "./sha256": new URL("../src/features/apps/sha256.ts", import.meta.url).href,
};
const hooks = registerHooks({
  resolve(specifier, context, next) {
    return next(context.parentURL === apiModule ? imports[specifier] ?? specifier : specifier, context);
  },
});
const { callDynamicApp, readDynamicRequest, readDynamicTask } = await import(apiModule);
hooks.deregister();
const { api, APIError } = await import(imports["@/client/api"]);

const bridge = readFileSync(new URL("../../internal/features/apps/contract/bridge.js", import.meta.url), "utf8");
const task = { taskId: "task-1", agentId: "work:task-1", messageId: "message-1" };
const queued = { ...task, status: "queued", returnContractStatus: "pending", expectedAction: "save_result" };

function bridgeFixture() {
  const listeners = new Map();
  const parent = { postMessage() {} };
  const window = {
    addEventListener: (name, callback) => listeners.set(name, callback),
    removeEventListener: (name) => listeners.delete(name),
  };
  runInNewContext(bridge, {
    window, parent, document: { currentScript: { dataset: { sproutAppNonce: "scope" } }, documentElement: { dataset: {} } },
    setTimeout: () => 1, clearTimeout() {},
  });
  const sent = [];
  const port = { postMessage: (message) => sent.push(structuredClone(message)), close() {} };
  return {
    sdk: window.sproutApp,
    sent,
    connect(pageNonce = "scope") {
      listeners.get("message")({ source: parent, ports: [port], data: { type: "sprout.app.connect", pageNonce, theme: "dark" } });
    },
    receive(message) { port.onmessage({ data: message }); },
    close() { listeners.get("pagehide")(); },
  };
}

test("app version is fixed and queued requests use the same public errors as live calls", async () => {
  const fixture = bridgeFixture();
  const { sdk } = fixture;
  assert.equal(sdk.version, 1);
  assert.equal(Reflect.set(sdk, "version", 2), false);
  const bad = sdk.query("read", { fn() {} });
  const good = sdk.query("read");
  fixture.connect();
  await assert.rejects(bad, { name: "AppError", code: "invalid_request" });
  assert.equal(fixture.sent.length, 1);
  fixture.receive({ type: "error", id: fixture.sent[0].id, code: "unexpected internal detail" });
  await assert.rejects(good, { code: "request_failed", message: "request_failed" });
  fixture.close();
  await assert.rejects(sdk.query("read"), { code: "page_closed" });
});

test("the publication bridge preserves a task handle from an action and requests status by its ID", async () => {
  const fixture = bridgeFixture();
  const admitted = fixture.sdk.action("begin", {}, "same-call");
  fixture.connect("unrelated-document");
  assert.deepEqual(fixture.sent, []);
  fixture.connect();
  assert.deepEqual(fixture.sent[0], { type: "request", id: "call-1", kind: "action", name: "begin", args: {}, actionCallId: "same-call" });
  fixture.receive({ type: "result", id: "call-1", data: null, revision: 4, task });
  assert.deepEqual((await admitted).task, task);

  const snapshot = fixture.sdk.task(task.taskId);
  assert.deepEqual(fixture.sent[1], { type: "request", id: "call-2", kind: "task", taskId: task.taskId });
  fixture.receive({ type: "result", id: "call-2", task: queued });
  assert.deepEqual((await snapshot).task, queued);
  await assert.rejects(fixture.sdk.task("../other"), { code: "invalid_task_id" });
  assert.equal(fixture.sent.length, 2);

  const pending = fixture.sdk.task(task.taskId);
  fixture.close();
  await assert.rejects(pending, { code: "page_closed" });
});

test("the parent binds a task request to the publication and validates the returned handle", async (t) => {
  const scope = { appId: "app-a", version: "1".repeat(64) };
  const message = { type: "request", id: "call-1", kind: "task", taskId: task.taskId };
  assert.deepEqual(readDynamicRequest(message), { id: "call-1", kind: "task", taskId: task.taskId });
  assert.equal(readDynamicRequest({ ...message, version: "2".repeat(64) }), undefined);
  assert.equal(readDynamicRequest({ ...message, appId: "app-b" }), undefined);
  assert.equal(readDynamicRequest({ ...message, taskId: "../other" }), undefined);
  const result = { ...queued, status: "completed", returnContractStatus: "satisfied", completedAction: "save_result", revision: 6 };
  let next = result;
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json(next));
  const signal = new AbortController().signal;
  assert.deepEqual(await readDynamicTask(scope, task.taskId, signal), result);
  const [url, options] = fetch.mock.calls[0].arguments;
  assert.equal(url, `/api/v1/apps/app-a/dynamic/agent-tasks/task-1?version=${scope.version}`);
  assert.equal(options.method ?? "GET", "GET");
  assert.equal(options.credentials, "same-origin");
  assert.equal(options.referrerPolicy, "same-origin");
  assert.equal(options.signal, signal);
  next = { ...queued, taskId: "wrong-id" };
  await assert.rejects(readDynamicTask(scope, task.taskId, signal), /Unexpected dynamic app task/);
});

test("action wire responses preserve optional tasks and retain the shape of ordinary receipts", async (t) => {
  const scope = { appId: "app-a", version: "1".repeat(64) };
  const signal = new AbortController().signal;
  const request = { id: "call-1", kind: "action", name: "begin", args: {}, actionCallId: "same-call" };
  const receipt = { data: null, revision: 4, task };
  let next = receipt;
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json(next));
  assert.deepEqual(await callDynamicApp(scope, request, signal), receipt);
  assert.equal(fetch.mock.calls[0].arguments[1].referrerPolicy, "same-origin");
  assert.deepEqual(JSON.parse(fetch.mock.calls[0].arguments[1].body), { action: "begin", args: {}, actionCallId: "same-call" });
  next = { data: { saved: true }, revision: 5, invalidatedQueries: ["items"] };
  assert.deepEqual(await callDynamicApp(scope, request, signal), next);
  next = { ...receipt, task: { ...task, messageId: null } };
  await assert.rejects(callDynamicApp(scope, request, signal), /Unexpected dynamic app task receipt/);
});

test("public search writes keep same-ID schedules in separate app scopes", async (t) => {
  const id = "refresh";
  const pathA = `/api/v1/permissions/tasks/app-a/${id}/public-search`;
  const pathB = `/api/v1/permissions/tasks/app-b/${id}/public-search`;
  const appPath = "/api/v1/permissions/apps/app-b/public-search";
  const fetch = t.mock.method(globalThis, "fetch", async (path) => path === pathA
    ? Response.json({ error: "permission revision changed" }, { status: 409 })
    : new Response(null, { status: 204 }));

  await assert.rejects(api.changePublicSearchRule({ category: "tasks", appId: "app-a", id }, 7, "deny"),
    (error) => error instanceof APIError && error.status === 409);
  assert.equal(await api.changePublicSearchRule({ category: "tasks", appId: "app-b", id }, 8, "allow"), undefined);
  assert.equal(await api.changePublicSearchRule({ category: "apps", id: "app-b" }, 9, "default"), undefined);
  assert.deepEqual(fetch.mock.calls.map(({ arguments: [url, init] }) => [url, init.method, JSON.parse(init.body)]), [
    [pathA, "PUT", { revision: 7, mode: "deny" }],
    [pathB, "PUT", { revision: 8, mode: "allow" }],
    [appPath, "PUT", { revision: 9, mode: "default" }],
  ]);
});
