import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import vm from "node:vm";
import { VoiceEchoGate } from "../src/features/voice/voice-echo.ts";
import { SpeechMeter } from "../src/features/voice/speech-meter.ts";
import { VoiceOutput } from "../src/features/voice/voice-output.ts";

const pcm = () => new Int16Array(480).fill(2048).buffer;

test("two loud blocks followed by echo are replaced by three silent blocks", () => {
  const gate = new VoiceEchoGate();
  for (let i = 0; i < 2; i++) assert.deepEqual(gate.filter(pcm(), 0.05, 0.01, true), []);
  const suppressed = gate.filter(pcm(), 0.0004, 0.01, true);
  assert.equal(suppressed.length, 3);
  for (const block of suppressed) assert.deepEqual(block, new ArrayBuffer(960));
  assert.equal(gate.stats().suppressedChunks, 3);
});

test("60ms above echo preserves the onset and reset closes the gate", () => {
  const gate = new VoiceEchoGate();
  const blocks = [pcm(), pcm(), pcm()];
  const result = blocks.flatMap((block) => gate.filter(block, 0.01, 0.01, true));
  for (const [i, block] of blocks.entries()) assert.equal(result[i], block);
  const soft = pcm();
  assert.equal(gate.filter(soft, 0.00001, 0.01, true)[0], soft);
  gate.reset();
  assert.deepEqual(gate.filter(soft, 0.00001, 0.01, true), [new ArrayBuffer(960)]);
  assert.equal(gate.filter(soft, 0.00001, 0, false)[0], soft);
  const report = gate.stats();
  assert.equal(report.passedChunks, 5);
  assert.equal(report.bargeIns, 1);
  assert.equal(report.micDbfsP95, -20);
  assert.equal(report.refDbfsP95, -20);
  const next = gate.stats();
  assert.equal(next.passedChunks, 5);
  assert.equal(next.bargeIns, 1);
  assert.equal(next.micDbfsP95, undefined);
});

test("the worklet measures post-gain reference separately from microphone PCM", async () => {
  const code = await readFile(new URL("../src/features/voice/voice-microphone.js", import.meta.url), "utf8");
  const messages = [];
  let Processor;
  vm.runInNewContext(code, {
    sampleRate: 48000,
    AudioWorkletProcessor: class { port = { postMessage: (data) => messages.push(data) }; },
    registerProcessor: (_, value) => { Processor = value; },
  });
  const worklet = new Processor();
  worklet.process([[new Float32Array(960)], [new Float32Array(960).fill(0.5)]]);
  assert.equal(messages[0].power, 0);
  assert.equal(messages[0].reference, 0.25);
  assert.equal(messages[0].buffer.byteLength, 960);
  assert.ok(new Int16Array(messages[0].buffer).every((v) => v === 0));
  const dictation = new Processor({ processorOptions: { sampleRate: 16000 } });
  dictation.process([[new Float32Array(960).fill(0.25)]]);
  assert.equal(messages[1].buffer.byteLength, 640);
  assert.equal(messages[1].reference, 0);
});

test("direct output requires an acknowledged all-mode echo reference", async () => {
  const output = new VoiceOutput();
  let constraints, connected;
  const node = { context: { destination: {} }, connect: (target) => { connected = target; } };
  await output.connect(node, {
    getCapabilities: () => ({ echoCancellation: [true, false, "all"] }),
    getConstraints: () => ({ noiseSuppression: true }),
    applyConstraints: async (c) => { constraints = c; },
    getSettings: () => ({ echoCancellation: "all" }),
  });
  assert.deepEqual(constraints, { noiseSuppression: true, echoCancellation: { exact: "all" } });
  assert.equal(connected, node.context.destination);
  output.close();
});

test("a long silent microphone never lowers the gate below -20 dB of echo", () => {
  const gate = new VoiceEchoGate();
  for (let i = 0; i < 500; i++) gate.filter(pcm(), 0, 0.01, true);
  assert.equal(gate.stats().echoGain, 0.01);
  // A residual burst at -20 dB stays below the 9 dB margin; a person near the phone does not.
  for (let i = 0; i < 5; i++) assert.equal(gate.filter(pcm(), 0.0007, 0.01, true)[0].byteLength, 960);
  assert.equal(gate.stats().bargeIns, 0);
  for (let i = 0; i < 3; i++) gate.filter(pcm(), 0.001, 0.01, true);
  const stats = gate.stats();
  assert.equal(stats.bargeIns, 1);
  assert.ok(Math.abs(stats.bargeMicDbfs + 30) < 0.01);
  assert.ok(stats.bargeThresholdDbfs < stats.bargeMicDbfs);
  assert.equal(gate.stats().bargeMicDbfs, undefined);
});

test("the gate expects the initial echo until the canceller has heard two seconds of playback", () => {
  const early = new VoiceEchoGate();
  for (let i = 0; i < 50; i++) early.filter(pcm(), 0, 0.01, true);
  for (let i = 0; i < 3; i++) early.filter(pcm(), 0.002, 0.01, true);
  assert.equal(early.stats().bargeIns, 0);
});

test("the waveform keeps one bar per 100 ms with the loudest block of it", () => {
  const meter = new SpeechMeter();
  for (let i = 0; i < 9; i++) meter.append(i === 2 ? 0.001 : 0, i * 20);
  assert.equal(meter.bars.length, 1);
  assert.equal(meter.bars[0].time, 80);
  assert.ok(Math.abs(meter.bars[0].level - 0.5) < 1e-9);
  assert.equal(meter.loudest, meter.bars[0].level);
});
