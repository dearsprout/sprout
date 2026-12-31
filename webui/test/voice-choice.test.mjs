import { test } from "node:test";
import assert from "node:assert/strict";
import { canChooseVoice } from "../src/features/identity/voice-choice.ts";

test("only an available catalog with multiple voices offers a choice", () => {
  assert.equal(canChooseVoice(), false);
  for (const status of ["empty", "unknown", "available"]) {
    for (const length of [0, 1, 2, 7]) {
      assert.equal(canChooseVoice({ status, voices: Array.from({ length }) }), status === "available" && length >= 2);
    }
  }
});
