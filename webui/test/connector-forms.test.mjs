import { test } from "node:test";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import React, { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { createJiti } from "jiti";
import { Window } from "happy-dom";

const window = new Window({ url: "https://sprout.example/", settings: {
  disableJavaScriptEvaluation: true, disableJavaScriptFileLoading: true, disableCSSFileLoading: true
} });
Object.assign(globalThis, { window, document: window.document, React, IS_REACT_ACT_ENVIRONMENT: true });
// A loading ring that leaves the page hands over to its content; motion is off here.
Object.assign(globalThis, { getComputedStyle: () => ({ opacity: "1" }), matchMedia: () => ({ matches: true }) });
const jiti = createJiti(import.meta.url, { jsx: true, alias: { "@": fileURLToPath(new URL("../src", import.meta.url)) } });
const { CredentialForm, SignInForm } = jiti("../src/features/connectors/credential-form.tsx");

function render(t, component, props) {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  act(() => root.render(createElement(component, props)));
  t.after(() => { act(() => root.unmount()); host.remove(); });
  return host;
}
const code = { id: "code", label: "连接码", kind: "secret", placeholder: "请填写" };

test("selecting an inbox uses only its own fields and clears the secret before a rejection", async t => {
  const host = render(t, CredentialForm, { id: "mail", refresh() {}, connection: {
    type: "credential", steps: [], variants: [{ id: "qq", label: "QQ 邮箱", steps: ["开启收发"],
      helpUrl: "https://service.mail.qq.com/", fields: [{ id: "email", kind: "email", label: "邮箱地址" }, code] }]
  } });
  assert.equal(host.querySelector("input"), null);
  const select = host.querySelector("select");
  act(() => { select.value = "qq"; select.dispatchEvent(new window.Event("change", { bubbles: true })); });
  assert.match(host.textContent, /开启收发/);
  assert.equal(host.querySelector("a").hostname, "service.mail.qq.com");
  const password = host.querySelector("[type=password]");
  password.value = "fixture";
  host.querySelector("[type=email]").value = "test@qq.com";
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json({ code: "credential_rejected", error: "请换一个授权码" }, { status: 422 }));
  await act(async () => { host.querySelector("form").requestSubmit(); });
  assert.equal(password.value, "");
  assert.equal(host.querySelector("[role=alert]").textContent, "请换一个授权码");
  const [path, opts] = fetch.mock.calls[0].arguments;
  assert.equal(path, "/api/v1/connectors/mail/credential");
  assert.deepEqual(JSON.parse(opts.body), { variant: "qq", fields: { email: "test@qq.com", code: "fixture" } });
});

test("music setup advances without showing the private key or requiring a connected state", async t => {
  let refreshes = 0;
  const host = render(t, CredentialForm, { id: "netease_music", refresh() { refreshes++; }, connection: {
    type: "credential", steps: [], fields: [{ id: "appId", kind: "text", label: "应用 ID" }, { id: "privateKey", kind: "multiline", label: "私钥" }]
  } });
  host.querySelector("input").value = "fixture";
  host.querySelector("textarea").value = "fixture-key";
  t.mock.method(globalThis, "fetch", async () => Response.json({ id: "netease_music", connection: { type: "sign_in" }, state: "disconnected" }));
  await act(async () => { host.querySelector("form").requestSubmit(); });
  assert.equal(host.querySelector("textarea").value, "");
  assert.equal(refreshes, 1);
});

test("the sign-in starts by itself and follows pending, expired, retry, scanned and connected", async t => {
  let refreshes = 0;
  const url = "https://music.163.com/login?key=fixture";
  const states = ["pending", "expired", "scanned", "connected"];
  const timers = [];
  t.mock.method(window, "setTimeout", (cb, ms) => { if (ms === 2000) timers.push(cb); return 0; });
  t.mock.method(globalThis, "fetch", async (path, options) => {
    if (options.method === "POST") return Response.json({ id: "unique", url, expiresAt: new Date(Date.now()+60000).toISOString() });
    return Response.json({ state: states.shift() });
  });
  const settle = () => act(async () => { await new Promise(done => setImmediate(done)); });
  const refresh = () => { refreshes++; };
  const host = render(t, SignInForm, { id: "netease_music", name: "网易云音乐", refresh,
    connection: { type: "sign_in", label: "登录", steps: [] } });
  await settle();
  assert.ok(host.querySelector("svg"));
  assert.equal(host.querySelector("a").href, url);
  await act(async () => timers.shift()());
  await settle();
  assert.equal(host.querySelector("a"), null);
  assert.match(host.textContent, /过期/);
  await act(async () => host.querySelector("button").click());
  await settle();
  assert.match(host.textContent, /已扫码/);
  await act(async () => timers.shift()());
  await settle();
  assert.equal(refreshes, 1);
});

test("a device code is copied on the way to its page and closing the card cancels the sign-in", async t => {
  const url = "https://github.com/login/device";
  const calls = [];
  t.mock.method(window, "setTimeout", () => 0);
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([options.method ?? "GET", path]);
    if (options.method === "POST") return Response.json({ id: "unique", url, code: "ABCD-1234", expiresAt: new Date(Date.now()+60000).toISOString() });
    return Response.json({ state: options.method === "DELETE" ? "expired" : "pending" });
  });
  const copied = [];
  Object.defineProperty(window.navigator, "clipboard", { configurable: true, value: { writeText: async text => { copied.push(text); } } });
  if (globalThis.navigator !== window.navigator) Object.defineProperty(globalThis, "navigator", { configurable: true, value: window.navigator });
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  await act(async () => root.render(createElement(SignInForm, { id: "github", name: "GitHub", refresh() {},
    connection: { type: "sign_in", signInType: "device_code", label: "登录", steps: [] } })));
  await act(async () => { await new Promise(done => setImmediate(done)); });
  assert.equal(host.querySelector("[data-testid=connector-device-code]").textContent, "ABCD-1234");
  assert.equal(host.querySelector("svg"), null);
  const link = host.querySelector("a");
  assert.equal(link.href, url);
  link.addEventListener("click", event => event.preventDefault());
  await act(async () => link.click());
  assert.deepEqual(copied, ["ABCD-1234"]);
  assert.match(host.textContent, /已复制/);
  act(() => root.unmount());
  host.remove();
  assert.deepEqual(calls.at(-1), ["DELETE", "/api/v1/connectors/github/sign-in/unique"]);
});
