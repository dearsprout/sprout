import { test } from "node:test";
import assert from "node:assert/strict";
import {
  advanceReveal, expansionMs, freshSegments, prepareChatMarkdownMapped, pruneReveals, revealEnd, revealFadeMs,
} from "../src/features/chat/stream-reveal.ts";

// The renderer's preparation before it was mapped; the mapped one must produce exactly the same text.
function legacyPrepare(text) {
  const joiner = "​";
  const lines = text.split("\n");
  let fenced = false;
  return lines.map((line, index) => {
    if (/^\s{0,3}(```|~~~)/.test(line)) {
      fenced = !fenced;
      return line;
    }
    if (fenced) return line;
    const next = lines[index + 1];
    const prepared = line.replaceAll("**", `${joiner}**${joiner}`);
    return line.trim() && next?.trim() && !/^\s{0,3}(```|~~~)/.test(next) ? `${prepared}  ` : prepared;
  }).join("\n");
}

test("a burst is let out over about a third of a second, and a short tail never crawls", () => {
  let progress = 0;
  for (let frame = 0; frame < 6; frame++) progress = advanceReveal(progress, 300, 16);
  assert.ok(progress > 60 && progress < 300, `after 6 frames: ${progress}`);
  for (let frame = 0; frame < 120; frame++) progress = advanceReveal(progress, 300, 16);
  assert.equal(progress, 300);
  // One character left still takes at most about 25 ms (40 characters a second).
  assert.equal(advanceReveal(299, 300, 25), 300);
  assert.equal(advanceReveal(5, 3, 16), 3);
});

test("the shown text never ends inside a surrogate pair", () => {
  const text = "好😀了";
  assert.equal(revealEnd(text, 2), 3);
  assert.equal(revealEnd(text, 1.9), 1);
  assert.equal(revealEnd(text, 99), text.length);
});

test("only stretches shown within the fade time are fresh, each with the time it has been visible", () => {
  const reveals = [{ length: 0, time: -Infinity }, { length: 4, time: 1000 }, { length: 9, time: 1200 }, { length: 12, time: 1290 }];
  assert.deepEqual(freshSegments(reveals, 1300), [
    { from: 0, to: 4, delay: -300 }, { from: 4, to: 9, delay: -100 }, { from: 9, to: 12, delay: -10 },
  ]);
  assert.deepEqual(freshSegments(reveals, 1000 + revealFadeMs + 1).map(({ from }) => from), [4, 9]);
  assert.deepEqual(pruneReveals(reveals, 1700), [{ length: 12, time: 1290 }]);
  assert.equal(pruneReveals(reveals, 1300), reveals);
});

test("mapped preparation matches the renderer's text and points at each original character", () => {
  const samples = [
    "第一行\n第二行**加粗**。\n\n- 列表\n- 项",
    "```js\nconst a = '**';\n```\n说明**重点**",
    "",
    "**",
    "a\n\nb",
  ];
  for (const sample of samples) {
    const mapped = prepareChatMarkdownMapped(sample);
    assert.equal(mapped.text, legacyPrepare(sample));
    for (let index = 0; index < sample.length; index++) {
      assert.equal(mapped.text[mapped.offset(index)], sample[index], `${JSON.stringify(sample)} @ ${index}`);
    }
    assert.equal(mapped.offset(sample.length), mapped.text.length);
  }
});

test("long and many-line replies expand once with a bounded duration", () => {
  assert.equal(expansionMs("字".repeat(239)), 0);
  assert.ok(expansionMs("字".repeat(240)) > 800);
  assert.ok(expansionMs("行\n".repeat(9)) > 0);
  assert.equal(expansionMs("字".repeat(10000)), 2200);
});
