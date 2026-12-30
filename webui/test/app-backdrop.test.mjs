import { test } from "node:test";
import assert from "node:assert/strict";

test("an app opens on its last background per appearance, and old apps make room", async () => {
  const stored = new Map();
  globalThis.localStorage = { getItem: (key) => stored.get(key) ?? null, setItem: (key, value) => stored.set(key, value) };
  globalThis.document = { documentElement: { dataset: { theme: "light" } } };
  const { rememberAppBackdrop, appBackdrop } = await import("../src/features/apps/app-backdrop.ts");
  rememberAppBackdrop("first", "rgb(1, 2, 3)");
  document.documentElement.dataset.theme = "dark";
  rememberAppBackdrop("first", "rgb(4, 5, 6)");
  assert.equal(appBackdrop("first", false), "rgb(1, 2, 3)");
  assert.equal(appBackdrop("first", true), "rgb(4, 5, 6)");
  for (let index = 0; index < 60; index++) rememberAppBackdrop(`app-${index}`, "rgb(0, 0, 0)");
  assert.equal(appBackdrop("first", true), undefined);
  assert.equal(appBackdrop("app-0", true), "rgb(0, 0, 0)");
  assert.equal(appBackdrop("app-59", false), undefined);
});
