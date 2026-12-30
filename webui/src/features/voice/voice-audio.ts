import microphoneModule from "./voice-microphone.js?url&no-inline";
import { stopAudio } from "@/lib/audio-player";
import { microphoneBlockBytes, voiceSampleRate } from "./capabilities";

import { VoiceEchoGate } from "./voice-echo";
import { VoiceOutput } from "./voice-output";

const outputLead = 0.025;
const interruptionGraceMs = 3000;
const maxOutputDeltaBytes = 1_048_576;

interface SpeechPart {
  itemId: string;
  contentIndex: number;
  responseId: string;
}

interface AudioPiece extends SpeechPart {
  startsAt: number;
  endsAt: number;
  source: AudioBufferSourceNode;
}

interface Truncation extends SpeechPart {
  playedMilliseconds: number;
}

export class VoiceAudio {
  private readonly context = new AudioContext({ latencyHint: "interactive" });
  private readonly output = new VoiceOutput();
  private readonly fade = this.context.createGain();
  private readonly duck = this.context.createGain();
  private readonly gate = new VoiceEchoGate();
  private tail?: number;
  private audible = false;
  private playbackChanged?: (playing: boolean) => void;
  private stream?: MediaStream;
  private input?: MediaStreamAudioSourceNode;
  private microphone?: AudioWorkletNode;
  private microphoneGeneration = 0;
  private mute?: GainNode;
  private pieces: AudioPiece[] = [];
  private closed = false;
  private interruption?: number;

  async capture(onPCM: (buffer: ArrayBuffer) => void, onEnded: () => void, onPlayback: (playing: boolean) => void) {
    this.playbackChanged = onPlayback;
    stopAudio();
    const prepareInput = navigator.mediaDevices.getUserMedia({
      audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
    }).then((stream) => {
      if (this.closed) stream.getTracks().forEach((track) => track.stop());
      else this.stream = stream;
    });
    await Promise.all([prepareInput, this.context.resume(), this.context.audioWorklet.addModule(microphoneModule)]);
    if (this.closed || !this.stream) return;
    // A phone call or another app can take the audio. Give it a moment to come back before the call ends.
    this.context.onstatechange = () => {
      window.clearTimeout(this.interruption);
      if (this.closed || this.context.state === "running") return;
      void this.context.resume().catch(() => undefined);
      this.interruption = window.setTimeout(() => {
        if (!this.closed && this.context.state !== "running") onEnded();
      }, interruptionGraceMs);
    };
    for (const track of this.stream.getAudioTracks()) track.addEventListener("ended", onEnded, { once: true });
    this.fade.connect(this.duck);
    await this.output.connect(this.duck, this.stream.getAudioTracks()[0], onEnded);
    if (this.closed) return;
    this.input = this.context.createMediaStreamSource(this.stream);
    this.microphone = new AudioWorkletNode(this.context, "sprout-microphone", { numberOfInputs: 2, channelCount: 1, outputChannelCount: [1] });
    this.microphone.port.onmessage = ({ data }) => {
      if (data?.generation === this.microphoneGeneration &&
          data.buffer instanceof ArrayBuffer && data.buffer.byteLength === microphoneBlockBytes) {
        for (const pcm of this.gate.filter(data.buffer, data.power, data.reference, this.audible)) onPCM(pcm);
      }
    };
    this.microphone.addEventListener("processorerror", onEnded, { once: true });
    this.mute = this.context.createGain();
    this.mute.gain.value = 0;
    this.input.connect(this.microphone);
    this.duck.connect(this.microphone, 0, 1);
    this.microphone.connect(this.mute).connect(this.context.destination);
  }

  stats() {
    void this.output.measureDelay();
    return this.gate.stats();
  }

  setDucked(ducked: boolean) {
    this.duck.gain.setTargetAtTime(ducked ? 0.25 : 1, this.context.currentTime, 0.015);
    if (!ducked) this.gate.reset();
  }

  private playback(playing: boolean) {
    if (this.audible === playing) return;
    this.audible = playing;
    this.gate.reset();
    this.playbackChanged?.(playing);
  }

  private finishPlayback() {
    if (this.closed || this.playing || this.tail !== undefined) return;
    const latency = this.context.currentTime - this.playedUntil();
    this.tail = window.setTimeout(() => {
      this.tail = undefined;
      if (!this.playing) this.playback(false);
    }, 200 + 1000 * latency);
  }

  setMuted(muted: boolean) {
    this.gate.reset();
    // Discard queued worklet messages from before either mute transition.
    this.microphoneGeneration += 1;
    this.microphone?.port.postMessage({ generation: this.microphoneGeneration, muted });
    for (const track of this.stream?.getAudioTracks() ?? []) track.enabled = !muted;
  }

  get playing() {
    return this.pieces.some((piece) => piece.endsAt > this.context.currentTime);
  }

  play(encoded: string, part: SpeechPart) {
    if (this.closed || encoded.length > maxOutputDeltaBytes * 2) return false;
    let bytes: string;
    try { bytes = atob(encoded); } catch { return false; }
    if (bytes.length === 0 || bytes.length % 2 !== 0 || bytes.length > maxOutputDeltaBytes) return false;

    const playedUntil = this.playedUntil();
    this.pieces = this.pieces.filter((piece) => piece.responseId === part.responseId || piece.endsAt > playedUntil);
    const pcm = this.context.createBuffer(1, bytes.length / 2, voiceSampleRate);
    const channel = pcm.getChannelData(0);
    for (let index = 0; index < channel.length; index++) {
      const value = bytes.charCodeAt(index * 2) | (bytes.charCodeAt(index * 2 + 1) << 8);
      channel[index] = (value << 16 >> 16) / 32768;
    }
    const source = this.context.createBufferSource();
    source.buffer = pcm;
    source.connect(this.fade);
    source.onended = () => {
      source.disconnect();
      this.finishPlayback();
    };
    const startsAt = Math.max(this.context.currentTime + outputLead, this.pieces.at(-1)?.endsAt ?? 0);
    window.clearTimeout(this.tail);
    this.tail = undefined;
    if (!this.playing) {
      this.fade.gain.cancelScheduledValues(startsAt);
      this.fade.gain.setValueAtTime(0, startsAt);
      this.fade.gain.linearRampToValueAtTime(1, startsAt + 0.2);
    }
    source.start(startsAt);
    this.playback(true);
    this.pieces.push({ ...part, startsAt, endsAt: startsAt + pcm.duration, source });
    return true;
  }

  interrupt(responseId?: string) {
    const playedUntil = this.playedUntil();
    const truncations = new Map<string, Truncation & { remaining: boolean }>();
    this.pieces = this.pieces.filter((piece) => {
      if (responseId && piece.responseId !== responseId) return true;
      const key = piece.itemId + ":" + piece.contentIndex;
      const current = truncations.get(key) ?? {
        itemId: piece.itemId, contentIndex: piece.contentIndex, responseId: piece.responseId,
        playedMilliseconds: 0, remaining: false,
      };
      current.playedMilliseconds += Math.max(0, Math.min(piece.endsAt, playedUntil) - piece.startsAt) * 1000;
      if (piece.endsAt > playedUntil) {
        current.remaining = true;
        piece.source.stop();
      }
      truncations.set(key, current);
      return false;
    });
    this.finishPlayback();
    return [...truncations.values()].filter((value) => value.remaining);
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    window.clearTimeout(this.tail);
    window.clearTimeout(this.interruption);
    this.playback(false);
    this.output.close();
    this.interrupt();
    this.microphone?.port.close();
    this.microphone?.disconnect();
    this.input?.disconnect();
    this.mute?.disconnect();
    this.fade.disconnect();
    this.duck.disconnect();
    this.stream?.getTracks().forEach((track) => track.stop());
    void this.context.close().catch(() => undefined);
  }

  private playedUntil() {
    const timestamp = this.context.getOutputTimestamp?.().contextTime ?? 0;
    const rendered = timestamp > 0 ? timestamp : this.context.currentTime - (this.context.outputLatency ?? this.context.baseLatency ?? 0);
    return Math.max(0, rendered - this.output.latency);
  }
}

export function encodePCM(buffer: ArrayBuffer) {
  return btoa(String.fromCharCode(...new Uint8Array(buffer)));
}
