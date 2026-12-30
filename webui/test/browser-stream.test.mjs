import { test } from "node:test";
import assert from "node:assert/strict";
import { fitsHeader } from "../src/features/browser/browser-stream.ts";

test("a stream picture may be a whole multiple of the page size, never another shape", () => {
  const page = { width: 390, height: 704 };
  assert.equal(fitsHeader(390, 704, page), true);
  assert.equal(fitsHeader(780, 1408, page), true);
  assert.equal(fitsHeader(780, 704, page), false);
  assert.equal(fitsHeader(585, 1056, page), false);
  assert.equal(fitsHeader(195, 352, page), false);
});
