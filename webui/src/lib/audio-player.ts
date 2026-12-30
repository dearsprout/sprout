import { useEffect, useState, useSyncExternalStore } from "react";

/** What a player away from its message shows and goes back to. */
export type AudioTrack = { id: string; name: string; messageID?: string };
export type AudioState = { url?: string; track?: AudioTrack; playing: boolean; loading: boolean; time: number; duration?: number; failed: boolean };

const idle: AudioState = { playing: false, loading: false, time: 0, failed: false };
let state = idle;
let node: HTMLAudioElement | undefined;
const listeners = new Set<() => void>();

function set(next: Partial<AudioState>) {
  state = { ...state, ...next };
  for (const listener of listeners) listener();
}

/** One element plays every audio attachment: starting one stops the other, and scrolling a message away does not stop it. */
function element() {
  if (node) return node;
  const audio = node = new Audio();
  const on = (name: string, change: () => Partial<AudioState>) => audio.addEventListener(name, () => { if (state.url) set(change()); });
  on("playing", () => ({ playing: true, loading: false }));
  on("waiting", () => ({ loading: true }));
  on("canplay", () => ({ loading: false }));
  on("pause", () => ({ playing: false, loading: false }));
  on("timeupdate", () => ({ time: audio.currentTime }));
  on("durationchange", () => ({ duration: Number.isFinite(audio.duration) ? audio.duration : undefined }));
  on("ended", () => ({ playing: false, time: 0 }));
  on("error", () => ({ playing: false, loading: false, failed: true }));
  return audio;
}

function start(url: string, time: number, track?: AudioTrack) {
  const audio = element();
  if (state.url !== url || state.failed) {
    state = { ...idle, url, track };
    audio.src = url;
  }
  if (Math.abs(audio.currentTime - time) > 0.01) audio.currentTime = time;
  set({ time, loading: true });
  audio.play().catch((failure: unknown) => {
    // Another file took its place, or it was paused before it began.
    if (state.url !== url || (failure instanceof DOMException && failure.name === "AbortError")) return;
    set({ playing: false, loading: false, failed: true });
  });
}

export function toggleAudio(url: string, track?: AudioTrack) {
  if (state.url === url && !node?.paused) node!.pause();
  else start(url, state.url === url && !state.failed ? state.time : 0, track ?? state.track);
}

/** Moves what plays or is paused; another file starts from there. */
export function seekAudio(url: string, time: number, track?: AudioTrack) {
  if (state.url !== url || state.failed) return start(url, time, track);
  element().currentTime = time;
  set({ time });
}

export function stopAudio() {
  if (!state.url) return;
  state = idle;
  node?.pause();
  node?.removeAttribute("src");
  node?.load();
  set({});
}

/** What plays or is paused, whichever message it belongs to. */
export function useCurrentAudio(): AudioState {
  return useSyncExternalStore((listener) => { listeners.add(listener); return () => listeners.delete(listener); }, () => state);
}

export function useAudio(url: string): AudioState {
  const current = useCurrentAudio();
  return current.url === url ? current : idle;
}

export type Waveform = { peaks: number[]; duration: number; missing?: boolean };

export const waveBars = 33;

/** The loudest sample of each stretch, against the loudest of all. */
export function peaksOf(samples: Float32Array, bars = waveBars): number[] {
  const peaks = Array.from({ length: bars }, (_, bar) => {
    let peak = 0;
    for (let i = Math.floor(bar * samples.length / bars), end = Math.floor((bar + 1) * samples.length / bars); i < end; i++) {
      peak = Math.max(peak, Math.abs(samples[i]));
    }
    return peak;
  });
  const top = Math.max(...peaks);
  return top > 0 ? peaks.map((peak) => peak / top) : peaks;
}

/** Larger files show an even line until they play: reading them only for the picture costs too much. */
const waveformLimit = 8 << 20;
const waveforms = new Map<string, Promise<Waveform>>();

async function readWaveform(url: string): Promise<Waveform> {
  const response = await fetch(url, { credentials: "same-origin" });
  if (response.status === 404) return { peaks: [], duration: 0, missing: true };
  if (!response.ok) throw new Error("无法读取音频。");
  // A low rate keeps the decoded copy small; the picture needs no more.
  const audio = await new OfflineAudioContext(1, 1, 8000).decodeAudioData(await response.arrayBuffer());
  return { peaks: peaksOf(audio.getChannelData(0)), duration: audio.duration };
}

export function useWaveform(url: string, size: number): Waveform | undefined {
  const [wave, setWave] = useState<{ url: string; value: Waveform }>();
  useEffect(() => {
    if (size > waveformLimit) return;
    let live = true;
    let reading = waveforms.get(url);
    if (!reading) waveforms.set(url, reading = readWaveform(url));
    reading.then((value) => { if (live) setWave({ url, value }); }, () => waveforms.delete(url));
    return () => { live = false; };
  }, [url, size]);
  return wave?.url === url ? wave.value : undefined;
}

export function clock(seconds: number | undefined) {
  if (seconds === undefined || !Number.isFinite(seconds)) return "-:--";
  const whole = Math.round(seconds);
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
}
