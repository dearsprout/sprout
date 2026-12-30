import assert from "node:assert/strict";
import { test } from "node:test";
import { createJiti } from "jiti";

const { clock, peaksOf } = createJiti(import.meta.url)("../src/lib/audio-player.ts");

test("a waveform keeps the loudest sample of each stretch, against the loudest of all", () => {
  assert.deepEqual(peaksOf(Float32Array.from([0, 0.25, -0.5, 0.125]), 2), [0.5, 1]);
  assert.deepEqual(peaksOf(new Float32Array(8), 2), [0, 0]);
  assert.deepEqual(peaksOf(new Float32Array(1), 3), [0, 0, 0]);
});

test("a length that is not known yet has no number", () => {
  assert.deepEqual([clock(undefined), clock(Infinity), clock(0), clock(9.6), clock(112)], ["-:--", "-:--", "0:00", "0:10", "1:52"]);
});
