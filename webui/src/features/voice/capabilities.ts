import type { VoiceCapabilities } from "@/client/api";

export const voiceProtocol = "sprout.voice.v1";
export const voiceSampleRate = 24_000;
export const microphoneBlockBytes = 960;

export function compatibleVoice(value: VoiceCapabilities) {
  return value.protocol === voiceProtocol && value.transport === "websocket" && value.encoding === "pcm_s16le"
    && value.sampleRate === voiceSampleRate && value.channels === 1 && value.maxInputBytes >= microphoneBlockBytes;
}

export function microphoneUnavailable() {
  if (!window.isSecureContext) return "网页使用麦克风需要 HTTPS。请改用 HTTPS 地址打开 Sprout。";
  if (!navigator.mediaDevices?.getUserMedia || typeof AudioContext !== "function" || typeof AudioWorkletNode !== "function") {
    return "此浏览器无法采集通话音频。";
  }
}
