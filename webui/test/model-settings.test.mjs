import assert from "node:assert/strict";
import { test } from "node:test";
import { api, APIError } from "../src/client/api.ts";
import { activeTextModels, localSpeechPending, localSpeechText, modelOptions, runtimeModelName, runtimeName } from "../src/features/models/model-options.ts";

test("model choices stay scoped to the selected provider and current chat models", () => {
  const role = { id: "main", providerId: "one", modelId: "a" };
  const providers = [
    { id: "one", roles: ["main"], models: [{ id: "a" }] },
    { id: "two", roles: ["main", "summary"], models: [{ id: "b" }, { id: "image" }] },
    { id: "voice", roles: ["call"], models: [{ id: "c" }] },
  ];
  const result = modelOptions({ ...role, providerId: "two" }, providers);
  assert.deepEqual(result.choices, providers.slice(0, 2));
  assert.deepEqual(result.provider.models, providers[1].models);
  assert.equal(modelOptions(role, providers).provider?.id, "one");
  assert.deepEqual(activeTextModels({ assignments: [], roles: [
    { id: "call", modelId: "c" }, { id: "summary", modelId: "b" }, { id: "background", modelId: "a" }, role,
  ] }), ["a", "b"]);
});

test("an external runtime replaces the provider's model and is named after its kind", () => {
  const roles = [{ id: "main", modelId: "a" }, { id: "background", modelId: "a" }, { id: "summary", modelId: "b" }];
  const agent = { runtime: "codex", modelId: "gpt" };
  assert.deepEqual(activeTextModels({ roles, assignments: [
    { id: "main", effective: agent }, { id: "background", effective: agent }, { id: "summary", effective: { runtime: "builtin", modelId: "b" } },
  ] }), ["gpt", "b"]);
  const codex = { name: "codex", type: "codex", models: [{ id: "gpt", name: "GPT" }] };
  assert.equal(runtimeName("codex", []), "Codex");
  assert.equal(runtimeName(undefined, [codex]), "Sprout 内置");
  assert.equal(runtimeName("work", [codex, { name: "work", type: "codex" }]), "Codex（work）");
  assert.equal(runtimeModelName(agent, [codex]), "GPT");
  assert.equal(runtimeModelName(agent, []), "gpt");
});

test("runtime queries and assignments", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => { calls.push([url, init.method ?? "GET", init.body && JSON.parse(init.body)]); return Response.json({}); });
  await api.serviceRuntimes(false);
  await api.serviceRuntimes(true);
  await api.serviceRuntimeModel("codex", "org/model");
  await api.assignServiceModel("feed", 7, {});
  assert.deepEqual(calls, [
    ["/api/v1/models/settings?runtimes=1", "GET", undefined],
    ["/api/v1/models/refresh?runtimes=1", "POST", undefined],
    ["/api/v1/models/runtimes/codex?modelId=org%2Fmodel", "GET", undefined],
    ["/api/v1/models/roles/feed", "PATCH", { revision: 7, assignment: {} }],
  ]);
});

test("settings refresh, atomic provider/model patch and conflict propagation", async (t) => {
  const calls = [];
  const snapshot = { revision: 4503599627370495, status: "applied", roles: [], providers: [] };
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push([url, init.method ?? "GET", init.body && JSON.parse(init.body)]);
    return calls.length === 4 ? Response.json({ error: "record conflict" }, { status: 409 }) : Response.json(snapshot);
  });
  assert.deepEqual(await api.serviceModelSettings(), snapshot);
  assert.deepEqual(await api.refreshServiceModels(), snapshot);
  assert.deepEqual(await api.setServiceModel("summary", snapshot.revision, "one", "org/model"), snapshot);
  await assert.rejects(api.setServiceModel("call", 1, "voice", "c"), (e) => e instanceof APIError && e.status === 409);
  assert.deepEqual(calls.slice(0, 3), [
    ["/api/v1/models/settings", "GET", undefined],
    ["/api/v1/models/refresh", "POST", undefined],
    ["/api/v1/models/roles/summary", "PATCH", { providerId: "one", modelId: "org/model", revision: snapshot.revision }],
  ]);
  assert.equal(calls.length, 4);
});

test("local dictation reports its download and stops asking once settled", () => {
  const local = { selected: true, state: "downloading", downloadedBytes: 299, totalBytes: 1000 };
  assert.equal(localSpeechText(local), "正在下载 29%");
  assert.equal(localSpeechText({ ...local, totalBytes: 0 }), "正在下载 0%");
  assert.equal(localSpeechPending(local), true);
  for (const state of ["ready", "failed", "unsupported"]) assert.equal(localSpeechPending({ ...local, state }), false);
  assert.equal(localSpeechPending({ ...local, selected: false }), false);
  assert.equal(localSpeechPending(undefined), false);
});
