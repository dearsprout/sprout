import { test } from "node:test";
import assert from "node:assert/strict";
import { formatMarkdown } from "../src/features/identity/markdown-format.ts";

test("bold and italic wrap the selection and unwrap it again", () => {
  const bold = formatMarkdown("say hello now", 4, 9, "bold");
  assert.deepEqual(bold, { text: "say **hello** now", start: 6, end: 11 });
  assert.deepEqual(formatMarkdown(bold.text, bold.start, bold.end, "bold"), { text: "say hello now", start: 4, end: 9 });
  assert.deepEqual(formatMarkdown("ab", 2, 2, "italic"), { text: "ab**", start: 3, end: 3 });
});

test("headings replace any other level and toggle off at the same level", () => {
  const h2 = formatMarkdown("# Title\nbody", 3, 3, "h2");
  assert.equal(h2.text, "## Title\nbody");
  assert.equal(h2.start, 8);
  assert.equal(formatMarkdown(h2.text, 3, 3, "h2").text, "Title\nbody");
  assert.equal(formatMarkdown("### a", 0, 0, "h2").text, "## a");
});

test("lists prefix every selected line and switch between kinds", () => {
  const text = "one\ntwo\nthree";
  const bullets = formatMarkdown(text, 0, 7, "bullet");
  assert.equal(bullets.text, "- one\n- two\nthree");
  assert.equal(formatMarkdown(bullets.text, 0, 11, "number").text, "1. one\n2. two\nthree");
  assert.equal(formatMarkdown(bullets.text, 0, 11, "bullet").text, "one\ntwo\nthree");
  assert.equal(formatMarkdown("a\nb\n", 0, 4, "bullet").text, "- a\n- b\n");
});
