import { useEffect } from "react";
import { api } from "@/client/api";

/**
 * The web has no transcription of its own: a browser either lacks speech recognition or sends the audio to its maker.
 * So the microphone button opens the model choices while the service cannot transcribe.
 */
let missing = false;

/** Reads the service's answer again, after the model settings changed or the page came back. */
export async function recheckDictation() {
  try {
    const found = await api.speechCapabilities();
    const local = found.localSpeech && found.localSpeech.state !== "unsupported";
    missing = !found.transcriptionAvailable && !found.streamingTranscriptionAvailable && !local;
  } catch { /* The last answer stays. */ }
  return missing;
}

/** Keeps the answer current while a composer is shown; the button asks for it when tapped. */
export function useDictationCheck(sessionId?: string) {
  useEffect(() => {
    void recheckDictation();
    const visible = () => { if (!document.hidden) void recheckDictation(); };
    document.addEventListener("visibilitychange", visible);
    return () => document.removeEventListener("visibilitychange", visible);
  }, [sessionId]);
  return () => missing;
}

export function browserProblem() {
  if (!window.isSecureContext) return "网页使用麦克风需要 HTTPS。请改用 HTTPS 地址打开 Sprout。";
  if (!navigator.mediaDevices?.getUserMedia || typeof AudioContext !== "function" || typeof AudioWorkletNode !== "function") {
    return "此浏览器无法录音，可以用键盘输入文字。";
  }
}
