import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { compile } from "tailwindcss";
import { cn } from "cn";

const tokens = readFileSync(new URL("../src/tokens.css", import.meta.url), "utf8");

test("Tailwind emits both density scales and excludes narrow Mac windows from phone sizing", async () => {
  const compiler = await compile(tokens + "\n@tailwind utilities;");
  const css = compiler.build(["text-base", "text-lg", "rounded-xl", "h-(--spacing-control)", "size-icon"]);
  assert.match(css, /:root:not\(\[data-native-shell="macos"\]\)/);
  for (const [name, desktop, phone] of [
    ["text-base", 14, 16], ["text-lg", 15, 17], ["text-lg--line-height", 22, 25],
    ["radius-xl", 12, 16], ["spacing-control", 32, 44], ["spacing-icon", 18, 22],
  ]) {
    const values = Array.from(css.matchAll(new RegExp("--" + name + ": (\\d+)px", "g")), m => Number(m[1]));
    assert.deepEqual(values, [desktop, phone], name);
  }
});

test("nested theme surfaces resolve their own foreground and background", async () => {
  const compiler = await compile(tokens + "\n@tailwind utilities;");
  const css = compiler.build(["bg-card", "text-muted-foreground", "text-foreground"]);
  assert.match(css, /background-color: var\(--card\)/);
  assert.match(css, /color: var\(--muted-foreground\)/);
  assert.match(css, /color: var\(--foreground\)/);
  for (const name of ["foreground", "muted-foreground", "background", "card", "ring", "primary", "border"]) {
    assert.equal(tokens.split("--" + name + ":").length - 1, 2, name);
  }
});

test("local component sizes can override token defaults without dropping text color", () => {
  assert.equal(cn("text-base text-foreground h-(--spacing-control)", "text-lg h-9"), "text-foreground text-lg h-9");
  assert.equal(cn("size-(--spacing-control)", "size-8"), "size-8");
});
