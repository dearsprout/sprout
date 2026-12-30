import assert from "node:assert/strict";
import test from "node:test";

// Exercise the actual store against browser storage/system events, using Node's native TS support.
const values = new Map([["sprout.portraitSize", "extraLarge"], ["sprout.portraitBackdrop", "dark"]]);
const listeners = new Map();
const media = { matches: false, addEventListener(type, callback) { listeners.set(`media:${type}`, callback); } };
let storageUnavailable = false;
const storage = {
  getItem(key) { if (storageUnavailable) throw Error("storage disabled"); return values.get(key) ?? null; },
  setItem(key, value) { if (storageUnavailable) throw Error("storage disabled"); values.set(key, value); },
};
globalThis.window = { localStorage: storage, matchMedia: () => media, addEventListener(type, callback) { listeners.set(type, callback); } };
globalThis.document = { documentElement: { dataset: {} } };
const prefs = await import("../src/lib/browser-theme.ts");

test("portrait preferences keep their selection", () => {
  assert.equal(values.get("sprout.portraitSize"), "extraLarge");
  assert.equal(values.get("sprout.portraitBackdrop"), "dark");
  prefs.setPortraitSize("small");
  prefs.setPortraitBackdrop("light");
  assert.equal(values.get("sprout.portraitSize"), "small");
  assert.equal(values.get("sprout.portraitBackdrop"), "light");
});

test("the avatar starts in the corner and only takes header room at the top", () => {
  assert.equal(prefs.parsePortraitPlacement(null), "corner");
  assert.equal(prefs.parsePortraitPlacement("elsewhere"), "corner");
  prefs.setPortraitPlacement("top");
  assert.equal(values.get("sprout.portraitPlacement"), "top");
  assert.equal(prefs.portraitSizeMetrics("hidden").diameter, 0);
});

test("system mode follows the OS while an explicit choice survives OS changes", () => {
  prefs.setBrowserTheme("system");
  media.matches = true;
  listeners.get("media:change")();
  assert.equal(document.documentElement.dataset.theme, "dark");
  prefs.setBrowserTheme("light");
  listeners.get("media:change")();
  assert.equal(document.documentElement.dataset.theme, "light");
  assert.equal(values.get("sprout.appearance"), "light");
});

test("another tab's mode change is applied and blocked storage still allows in-tab changes", () => {
  values.set("sprout.appearance", "dark");
  listeners.get("storage")({ key: "sprout.appearance", storageArea: storage });
  assert.equal(document.documentElement.dataset.theme, "dark");
  storageUnavailable = true;
  assert.doesNotThrow(() => prefs.setBrowserTheme("light"));
  assert.equal(document.documentElement.dataset.theme, "light");
  assert.doesNotThrow(() => prefs.setPortraitSize("small"));
  storageUnavailable = false;
});
