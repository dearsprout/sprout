import { test } from "node:test";
import assert from "node:assert/strict";

test("a dialog keeps its status bar colour when a layer below it closes first", async () => {
  const meta = { content: "", setAttribute(_, value) { this.content = value; } };
  const painted = [];
  const edge = { style: {} };
  globalThis.MutationObserver = class { observe() {} };
  globalThis.getComputedStyle = (element) => ({ backgroundColor: element.color });
  globalThis.window = { innerWidth: 402, matchMedia: () => ({ matches: true, addEventListener() {} }) };
  globalThis.document = {
    documentElement: { dataset: { theme: "light" } }, body: { style: {} }, querySelector: () => meta, getElementById: () => edge,
    createElement: () => ({ getContext: () => ({ set fillStyle(value) { painted.push(value); }, fillRect() {}, getImageData: () => ({ data: [1, 2, 3, 255] }) }) }),
  };
  const { coverForDialog } = await import("../src/lib/canvas.ts");
  const page = { offsetTop: 200, offsetWidth: 402 };
  const closeSheet = coverForDialog(page, { color: "sheet dim" });
  const closeDialog = coverForDialog(page, { color: "dialog dim" });
  painted.length = 0;
  closeSheet();
  assert.deepEqual(painted, ["#f8f8f8", "dialog dim"]);
  closeDialog();
  assert.equal(meta.content, "#f8f8f8");
  assert.equal(edge.style.backgroundColor, "#f8f8f8");
});
