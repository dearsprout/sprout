class SproutMicrophone extends AudioWorkletProcessor {
  constructor(options) {
    super();
    // Calls capture 24 kHz; dictation asks for 16 kHz. Blocks hold 20 ms either way.
    this.outputRate = options?.processorOptions?.sampleRate ?? 24000;
    this.blockBytes = (this.outputRate / 50) * 2;
    this.inputPerSample = sampleRate / this.outputRate;
    this.setCapture(0, false);
    this.port.onmessage = ({ data }) => this.setCapture(data.generation, data.muted);
  }

  setCapture(generation, muted) {
    this.generation = generation;
    this.muted = muted;
    this.power = this.reference = 0;
    this.remaining = this.inputPerSample;
    this.sum = 0;
    this.buffer = new DataView(new ArrayBuffer(this.blockBytes));
    this.offset = 0;
  }

  process(inputs) {
    const channel = inputs[0]?.[0];
    if (this.muted || !channel) return true;

    // Average the source interval for each output sample, including
    // fractional intervals crossing AudioWorklet block boundaries.
    const speaker = inputs[1]?.[0];
    for (let i = 0; i < channel.length; i++) {
      const value = channel[i];
      const ref = speaker?.[i] ?? 0;
      let weight = 1;
      while (weight > 1e-9) {
        const used = Math.min(weight, this.remaining);
        this.sum += value * used;
        this.power += value * value * used;
        this.reference += ref * ref * used;
        this.remaining -= used;
        weight -= used;
        if (this.remaining > 1e-9) continue;
        const normalized = Math.max(-1, Math.min(1, this.sum / this.inputPerSample));
        const pcm = Math.round(normalized * (normalized < 0 ? 32768 : 32767));
        this.buffer.setInt16(this.offset, pcm, true);
        this.offset += 2;
        if (this.offset === this.buffer.byteLength) {
          const completed = this.buffer.buffer;
          const length = sampleRate / 50;
          this.port.postMessage({ generation: this.generation, buffer: completed,
            power: this.power / length, reference: this.reference / length }, [completed]);
          this.power = this.reference = 0;
          this.buffer = new DataView(new ArrayBuffer(this.blockBytes));
          this.offset = 0;
        }
        this.remaining = this.inputPerSample;
        this.sum = 0;
      }
    }
    return true;
  }
}

registerProcessor("sprout-microphone", SproutMicrophone);
