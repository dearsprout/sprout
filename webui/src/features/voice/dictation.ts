import { useEffect, useRef, useState } from "react";
import { APIError, ConnectionError, api } from "@/client/api";
import type { SpeechCapabilities } from "@/client/api";
import { stopAudio } from "@/lib/audio-player";
import { browserProblem, recheckDictation, useDictationCheck } from "./dictation-support";
import { needsHTTPS } from "./https-help";
import { SpeechMeter } from "./speech-meter";
import microphoneModule from "./voice-microphone.js?url&no-inline";

/**
 * Composer dictation (docs/tech/voice.md). Records 16 kHz mono PCM16LE. As on iOS, the words arrive once recording
 * stops: a service that takes the whole recording gets it uploaded, and one that only streams gets it over
 * `sprout.asr.v1`, whose `partial` frames are not shown. Dictation only fills the draft; sending stays with the user.
 */
const sampleRate = 16_000;
const blockBytes = 640;
const minBytes = 3_200;
const maxBytes = 960_000;
const asrProtocol = "sprout.asr.v1";
const readyDeadlineMs = 8_000;
const finishDeadlineMs = 15_000;
const maxBufferedBytes = 64_000;
/** iOS `silenceThreshold`: a recording that never rose above room noise is not worth sending. */
const silenceLevel = 0.04;

export type DictationPhase = "idle" | "starting" | "recording" | "finishing";

type Frame = { type?: string; text?: string; code?: string };

type Run = {
  sessionId: string;
  microphone: DictationMicrophone;
  meter: SpeechMeter;
  sendWhenDone: boolean;
  chunks: ArrayBuffer[];
  bytes: number;
  uploadAvailable: boolean;
  maxChunk: number;
  socket?: WebSocket;
  ready: boolean;
  sent: number;
  stopping: boolean;
  done: boolean;
  timer?: number;
  upload?: AbortController;
};

class DictationMicrophone {
  private readonly context = new AudioContext({ latencyHint: "interactive" });
  private stream?: MediaStream;
  private input?: MediaStreamAudioSourceNode;
  private node?: AudioWorkletNode;
  private sink?: GainNode;
  private closed = false;

  async start(onPCM: (buffer: ArrayBuffer, power: number) => void, onEnded: () => void) {
    stopAudio();
    const prepareInput = navigator.mediaDevices.getUserMedia({
      audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
    }).then((stream) => {
      if (this.closed) stream.getTracks().forEach((track) => track.stop());
      else this.stream = stream;
    });
    await Promise.all([prepareInput, this.context.resume(), this.context.audioWorklet.addModule(microphoneModule)]);
    if (this.closed || !this.stream) return;
    // Another app or a phone call took the audio: keep what was said, as iOS does on an interruption.
    this.context.onstatechange = () => { if (!this.closed && this.context.state !== "running") onEnded(); };
    for (const track of this.stream.getAudioTracks()) track.addEventListener("ended", onEnded, { once: true });
    this.input = this.context.createMediaStreamSource(this.stream);
    this.node = new AudioWorkletNode(this.context, "sprout-microphone", {
      channelCount: 1, outputChannelCount: [1], processorOptions: { sampleRate },
    });
    this.node.port.onmessage = ({ data }) => {
      if (!this.closed && data?.buffer instanceof ArrayBuffer && data.buffer.byteLength === blockBytes) onPCM(data.buffer, data.power);
    };
    this.node.addEventListener("processorerror", onEnded, { once: true });
    this.sink = this.context.createGain();
    this.sink.gain.value = 0;
    this.input.connect(this.node);
    this.node.connect(this.sink).connect(this.context.destination);
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    this.node?.port.close();
    this.node?.disconnect();
    this.input?.disconnect();
    this.sink?.disconnect();
    this.stream?.getTracks().forEach((track) => track.stop());
    void this.context.close().catch(() => undefined);
  }
}

function microphoneError(error: unknown) {
  if (error instanceof DOMException) {
    if (error.name === "NotAllowedError" || error.name === "SecurityError") return "未获取麦克风权限。请在浏览器设置中允许 Sprout 使用麦克风。";
    if (error.name === "NotFoundError") return "没有检测到可用的麦克风。";
    if (error.name === "NotReadableError") return "暂时无法读取麦克风。";
  }
  return "无法开始录音，请重试。";
}

function uploadError(error: unknown) {
  if (error instanceof APIError) {
    switch (error.status) {
      case 404: return "当前会话已不可用。";
      case 413: return "录音超过 30 秒，请分段输入。";
      // The service answers 502 both when recognition fails upstream and when it heard no words.
      case 502: return "没有识别出文字，请再说一次。";
      case 503: return "语音输入暂时不可用，请稍后重试。";
    }
  }
  if (error instanceof ConnectionError) return "网络连接失败，语音没有识别。";
  return "语音识别失败，请重试。";
}

function streamError(code?: string) {
  switch (code) {
    case "session_unavailable": return "当前会话已不可用。";
    case "audio_limit": return "录音超过 30 秒，请分段输入。";
    case "invalid_audio": return "录音格式无效，请重试。";
    default: return "语音识别失败，请重试。";
  }
}

function transcriptionSocket(sessionId: string) {
  const url = new URL(api.speechTranscriptionStreamPath(sessionId), window.location.origin);
  if (url.origin !== window.location.origin) throw new Error("Invalid transcription connection");
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  return new WebSocket(url, asrProtocol);
}

interface Options {
  sessionId?: string;
  /** The dictated text. An empty string withdraws the draft. */
  onText: (text: string) => void;
  onNotice: (message: string) => void;
  /** `finishAndSend` was asked for and the words, if any, are in the draft. Not called when recognition failed. */
  onSend: () => void;
  /** The service has no model for dictation. */
  onUnconfigured: () => void;
}

export function useDictation({ sessionId, onText, onNotice, onSend, onUnconfigured }: Options) {
  const unconfigured = useDictationCheck(sessionId);
  const [phase, setPhase] = useState<DictationPhase>("idle");
  const [sending, setSending] = useState(false);
  const [recording, setRecording] = useState<{ startedAt: number; meter: SpeechMeter }>();
  const current = useRef<Run | null>(null);
  const callbacks = useRef({ onText, onNotice, onSend });
  callbacks.current = { onText, onNotice, onSend };

  useEffect(() => () => {
    const run = current.current;
    current.current = null;
    if (run) release(run);
  }, [sessionId]);

  function release(run: Run) {
    run.done = true;
    window.clearTimeout(run.timer);
    run.microphone.close();
    run.upload?.abort();
    const socket = run.socket;
    run.socket = undefined;
    if (socket && socket.readyState <= WebSocket.OPEN) socket.close();
  }

  function reset() {
    setPhase("idle");
    setSending(false);
    setRecording(undefined);
  }

  function settle(run: Run, text?: string, notice?: string) {
    if (current.current !== run) return;
    current.current = null;
    release(run);
    reset();
    if (text !== undefined) callbacks.current.onText(text);
    if (notice) callbacks.current.onNotice(notice);
    else if (run.sendWhenDone) callbacks.current.onSend();
  }

  function deliver(run: Run, text: string) {
    if (text.trim()) settle(run, text);
    else settle(run, "", "没有识别到语音。");
  }

  async function upload(run: Run) {
    if (current.current !== run || run.upload) return;
    window.clearTimeout(run.timer);
    if (!run.uploadAvailable) {
      settle(run, "", "语音识别失败，请重试。");
      return;
    }
    if (run.bytes < minBytes) {
      settle(run, "", "录音太短，请说完后再停止。");
      return;
    }
    if (run.meter.loudest < silenceLevel) {
      settle(run, "", "没有听到声音，请检查麦克风后重试。");
      return;
    }
    run.upload = new AbortController();
    try {
      const { text } = await api.transcribeSpeech(run.sessionId, new Blob(run.chunks), run.upload.signal);
      deliver(run, typeof text === "string" ? text : "");
    } catch (error) {
      if (!run.upload.signal.aborted) settle(run, "", uploadError(error));
    }
  }

  /** The stream is gone without a final result: keep recording and upload the audio when recording stops. */
  function abandonStream(run: Run, code?: string) {
    if (current.current !== run || !run.socket) return;
    const socket = run.socket;
    run.socket = undefined;
    if (socket.readyState <= WebSocket.OPEN) socket.close();
    window.clearTimeout(run.timer);
    const recoverable = !code || code === "provider_unavailable" || code === "provider_failed" || code === "transcription_timeout";
    if (!recoverable || !run.uploadAvailable) {
      settle(run, "", streamError(code));
      return;
    }
    if (run.stopping) void upload(run);
  }

  function flush(run: Run) {
    const socket = run.socket;
    if (!socket || !run.ready || socket.readyState !== WebSocket.OPEN) return;
    while (run.sent < run.chunks.length && socket.bufferedAmount < maxBufferedBytes) {
      const chunk = run.chunks[run.sent];
      if (chunk.byteLength > run.maxChunk) {
        abandonStream(run, "invalid_audio");
        return;
      }
      socket.send(chunk);
      run.sent += 1;
    }
  }

  function finishStream(run: Run) {
    const socket = run.socket;
    if (!socket || !run.ready) return;
    flush(run);
    if (run.sent < run.chunks.length) {
      // Wait for the socket to drain before telling the service the audio is complete.
      run.timer = window.setTimeout(() => finishStream(run), 50);
      return;
    }
    socket.send(JSON.stringify({ type: "finish" }));
    run.timer = window.setTimeout(() => abandonStream(run), finishDeadlineMs);
  }

  function openStream(run: Run) {
    let socket: WebSocket;
    try { socket = transcriptionSocket(run.sessionId); }
    catch { return; }
    run.socket = socket;
    socket.binaryType = "arraybuffer";
    run.timer = window.setTimeout(() => { if (!run.ready) abandonStream(run); }, readyDeadlineMs);
    socket.onopen = () => {
      if (socket.protocol !== asrProtocol) abandonStream(run);
    };
    socket.onmessage = ({ data }) => {
      if (current.current !== run || run.socket !== socket || typeof data !== "string") return;
      let frame: Frame;
      try { frame = JSON.parse(data); } catch { return; }
      switch (frame?.type) {
        case "ready":
          run.ready = true;
          window.clearTimeout(run.timer);
          if (run.stopping) finishStream(run);
          else flush(run);
          break;
        case "final":
          deliver(run, typeof frame.text === "string" ? frame.text : "");
          break;
        case "error":
          abandonStream(run, frame.code);
          break;
      }
    };
    socket.onclose = () => {
      if (run.socket === socket) abandonStream(run);
    };
  }

  function stop() {
    const run = current.current;
    if (!run || run.stopping) return;
    run.stopping = true;
    run.microphone.close();
    setPhase("finishing");
    if (run.socket) {
      if (run.ready) finishStream(run);
    } else {
      void upload(run);
    }
  }

  /** Drops the recording without changing the draft further. */
  function cancel() {
    const run = current.current;
    if (!run) return;
    current.current = null;
    release(run);
    reset();
  }

  /** Stops, waits for the words and sends the draft. */
  function finishAndSend() {
    const run = current.current;
    if (!run || run.sendWhenDone || phase === "starting") return;
    run.sendWhenDone = true;
    setSending(true);
    stop();
  }

  async function start() {
    if (current.current) return;
    // It may have been configured on another device since; the last answer alone would ask again.
    if (unconfigured() && await recheckDictation()) {
      onUnconfigured();
      return;
    }
    if (current.current) return;
    if (!sessionId) {
      onNotice("请先发送一条消息，再使用语音输入。");
      return;
    }
    if (needsHTTPS()) return;
    const unavailable = browserProblem();
    if (unavailable) {
      onNotice(unavailable);
      return;
    }
    let microphone: DictationMicrophone;
    try { microphone = new DictationMicrophone(); }
    catch (error) {
      onNotice(microphoneError(error));
      return;
    }
    const run: Run = {
      sessionId, microphone, meter: new SpeechMeter(), sendWhenDone: false, chunks: [], bytes: 0, uploadAvailable: false, maxChunk: 3_200,
      ready: false, sent: 0, stopping: false, done: false,
    };
    current.current = run;
    setPhase("starting");

    let capabilities: SpeechCapabilities;
    try {
      capabilities = await api.speechCapabilities();
    } catch {
      settle(run, undefined, "暂时无法读取语音输入配置，请稍后重试。");
      return;
    }
    if (current.current !== run) return;
    const streams = capabilities.streamingTranscriptionAvailable === true && capabilities.transcriptionProtocol === asrProtocol;
    run.uploadAvailable = capabilities.transcriptionAvailable === true;
    const streaming = streams && !run.uploadAvailable;
    run.maxChunk = capabilities.maxTranscriptionChunkBytes || run.maxChunk;
    if (!streams && !run.uploadAvailable) {
      const local = capabilities.localSpeech && capabilities.localSpeech.state !== "unsupported";
      settle(run, undefined, !local ? undefined
        : capabilities.localSpeech?.state === "failed" ? "本机听写没有准备好，请在设置的「听写」中重试。" : "本机听写正在准备，请稍后再试。");
      if (!local) onUnconfigured();
      return;
    }

    try {
      await microphone.start((buffer, power) => {
        if (current.current !== run || run.stopping) return;
        if (run.bytes + buffer.byteLength > maxBytes) {
          stop();
          return;
        }
        run.meter.append(power, performance.now());
        run.chunks.push(buffer);
        run.bytes += buffer.byteLength;
        flush(run);
      }, () => {
        if (current.current === run && !run.stopping) stop();
      });
    } catch (error) {
      settle(run, undefined, microphoneError(error));
      return;
    }
    if (current.current !== run) return;
    if (streaming) openStream(run);
    setRecording({ startedAt: Date.now(), meter: run.meter });
    setPhase("recording");
  }

  function toggle() {
    if (phase === "recording") stop();
    else if (phase === "starting") cancel();
    else if (phase === "idle") void start();
  }

  return {
    phase, active: phase !== "idle", sending, startedAt: recording?.startedAt, meter: recording?.meter,
    toggle, stop, cancel, finishAndSend,
  };
}
