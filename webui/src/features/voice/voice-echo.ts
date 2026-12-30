// Input and reference powers are measured over the same 20 ms render blocks.
const speechFloor = 0.00006;
const margin = 8;
const audibleReference = 0.000004;
const initialGain = 0.04;
// Never expect less than -20 dB of echo: the canceller is silent most of the time and then lets short bursts through,
// so a lower estimate only measures the silence. It also needs about two seconds of speaker audio to converge.
const leastGain = 0.01;
const convergenceBlocks = 100;
const silentBlock = new ArrayBuffer(960);

function percentile(power: number[], p: number) {
  if (!power.length) return undefined;
  const value = power.sort((a, b) => a - b)[Math.ceil(power.length * p) - 1];
  return 10 * Math.log10(Math.max(value, 1e-12));
}

export class VoiceEchoGate {
  private references: number[] = [];
  private pending: ArrayBuffer[] = [];
  private open = false;
  private gain = initialGain;
  private audible = 0;
  private barge?: { mic: number; threshold: number };
  private passed = 0;
  private suppressed = 0;
  private bargeIns = 0;
  private micLevels: number[] = [];
  private refLevels: number[] = [];

  reset() {
    this.open = false;
    this.references = [];
    this.pending = [];
  }

  filter(pcm: ArrayBuffer, power: number, reference: number, playing: boolean) {
    this.micLevels.push(power);
    this.refLevels.push(reference);
    if (!playing || this.open) {
      this.passed++;
      return [pcm];
    }

    // Cover the speaker path and room tail without using queued future audio.
    this.references.push(reference);
    if (this.references.length > 10) this.references.shift();
    const expected = Math.max(...this.references);
    if (reference > audibleReference) this.audible++;
    const gain = this.audible < convergenceBlocks ? Math.max(this.gain, initialGain) : this.gain;
    const threshold = Math.max(speechFloor, gain * expected * margin);
    if (power > threshold) {
      this.pending.push(pcm);
      if (this.pending.length < 3) return [];
      this.open = true;
      this.bargeIns++;
      this.barge = { mic: power, threshold };
      this.passed += this.pending.length;
      return this.pending.splice(0);
    }
    // Learn on quiet frames only. Don't train on a person talking over playback.
    if (reference > audibleReference && power < speechFloor) {
      const ratio = power / expected;
      this.gain = Math.max(leastGain, Math.min(4, this.gain + (ratio - this.gain) * (ratio < this.gain ? 0.1 : 0.02)));
    }
    const count = this.pending.length + 1;
    this.pending = [];
    this.suppressed += count;
    return Array<ArrayBuffer>(count).fill(silentBlock);
  }

  stats() {
    const stats = {
      suppressedChunks: this.suppressed, passedChunks: this.passed, bargeIns: this.bargeIns,
      echoGain: this.gain, micDbfsP50: percentile(this.micLevels, 0.5),
      micDbfsP95: percentile(this.micLevels, 0.95), refDbfsP95: percentile(this.refLevels, 0.95),
      bargeMicDbfs: this.barge && percentile([this.barge.mic], 1),
      bargeThresholdDbfs: this.barge && percentile([this.barge.threshold], 1),
    };
    this.barge = undefined;
    this.micLevels = [];
    this.refLevels = [];
    return stats;
  }
}
