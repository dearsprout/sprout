/**
 * Microphone levels for the composer's waveform (iOS `SpeechLevelMeter`): one bar per 100 ms, the loudest 20 ms block
 * in it, from -50 dBFS (0) to -10 dBFS (1).
 */
const blocksPerBar = 5;
const keptBars = 90;

export interface LevelBar { level: number; time: number }

export class SpeechMeter {
  bars: LevelBar[] = [];
  loudest = 0;
  private peak = 0;
  private blocks = 0;

  /** `power` is the mean square of one block; `time` is in milliseconds on the clock the waveform draws with. */
  append(power: number, time: number) {
    const decibels = 10 * Math.log10(Math.max(power, 1e-10));
    const level = Math.min(1, Math.max(0, (decibels + 50) / 40));
    this.peak = Math.max(this.peak, level);
    this.loudest = Math.max(this.loudest, level);
    this.blocks += 1;
    if (this.blocks < blocksPerBar) return;
    this.bars.push({ level: this.peak, time });
    if (this.bars.length > keptBars) this.bars.shift();
    this.peak = 0;
    this.blocks = 0;
  }
}
