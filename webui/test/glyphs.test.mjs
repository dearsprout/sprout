import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { glyphPaths } from "../src/components/ui/glyph-paths.ts";

// The Web glyph set is generated from clients/ios/Symbols/default.py; every iOS Glyph case must exist.
test("every iOS Glyph case has Web geometry on the 26-unit canvas", async () => {
  const swift = await readFile(new URL("../../clients/ios/Sprout/Design/Glyph.swift", import.meta.url), "utf8").catch(() => undefined);
  const names = swift ? [...swift.matchAll(/case \w+ = "sprout\.([a-z.]+)"/g)].map((match) => match[1]) : [];
  if (!swift) return; // The public repository has no iOS sources to compare with.
  assert.ok(names.length >= 40);
  for (const name of names) assert.ok(name in glyphPaths, `missing glyph ${name}`);
  for (const [name, glyph] of Object.entries(glyphPaths)) {
    assert.ok(glyph.d || glyph.f, `${name} draws nothing`);
    for (const number of `${glyph.d} ${glyph.f}`.match(/-?\d+(?:\.\d+)?/g) ?? []) {
      assert.ok(Number(number) >= -1 && Number(number) <= 27, `${name} leaves the canvas: ${number}`);
    }
  }
});
