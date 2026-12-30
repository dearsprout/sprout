import { useEffect, useRef, useState } from "react";
import { APIError, api, newRequestID } from "@/client/api";
import type { VoiceCall } from "@/client/api";
import { microphoneUnavailable, voiceProtocol } from "./capabilities";
import { encodePCM, VoiceAudio } from "./voice-audio";

const maxBufferedBytes = 192_000;
const callDeadlineMs = 30_000;
const controlDeadlineMs = 5_000;
const microphoneInputDeadlineMs = 8_000;
const providerUnavailable = "语音服务暂时不可用。";
const contextUnavailable = "通话上下文暂时不可用，通话已停止。";
const transcriptUnavailable = "通话转写存储暂时不可用，通话已停止。";
const microphoneInputMissing = "麦克风没有音频输入，请检查后重试。";

function callFailureMessage(reason: string | undefined, providerFailed: boolean | undefined, fallback: string) {
  if (providerFailed || reason === "provider_unavailable") return providerUnavailable;
  if (reason === "context_unavailable") return contextUnavailable;
  if (reason === "transcript_unavailable") return transcriptUnavailable;
  return fallback;
}

type Phase = "idle" | "microphone" | "dialing" | "active" | "stopping" | "unconfirmed" | "ended" | "failed";
type CallView = { phase: Phase; message?: string; speaking?: "user" | "assistant" };

type CallRun = {
  sessionId: string;
  /** For a call being answered, the incoming call's ID until the service names the call. */
  id: string;
  incoming?: string;
  audio: VoiceAudio;
  dialed: boolean;
  admitted?: boolean;
  muted: boolean;
  socket?: WebSocket;
  deadline?: number;
  inputDeadline?: number;
  receivedInput?: boolean;
  inputTimedOut?: boolean;
  active?: boolean;
  endRequested?: boolean;
  reconciling?: boolean;
  providerFailed?: boolean;
  statsTimer?: number;
  supportsTruncate: boolean;
  interruptions: Set<string>;
};

type MediaFrame = {
  type: string;
  call?: VoiceCall;
  code?: string;
  delta?: string;
  responseId?: string;
  itemId?: string;
  contentIndex?: number;
  response?: { id?: string; status?: string };
};

function dialError(error: unknown, answering = false) {
  if (answering && error instanceof APIError) {
    return error.status === 409 ? "这通电话已经结束，或已在其他设备接听。" : "无法接听这通电话。";
  }
  if (error instanceof APIError) {
    switch (error.status) {
      case 404: return "当前会话已不可用。";
      case 409: return "此会话已有一通活动语音通话。";
      case 429: return "服务的通话已满，请稍后重试。";
      case 503: return "服务目前无法开始语音通话。";
    }
  }
  if (error instanceof DOMException) {
    if (error.name === "NotAllowedError" || error.name === "SecurityError") return "未获取麦克风权限。";
    if (error.name === "NotFoundError") return "没有检测到可用的麦克风。";
    if (error.name === "NotReadableError") return "暂时无法读取麦克风。";
  }
  return "未能建立语音通话，请重试。";
}

function voiceSocket(sessionId: string, id: string, token: string) {
  const url = new URL(api.voiceCallStreamPath(sessionId, id), window.location.origin);
  if (url.origin !== window.location.origin || !/^[A-Za-z0-9_-]+$/.test(token)) throw new Error("Invalid voice connection");
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  return new WebSocket(url, [voiceProtocol, "sprout.voice.token." + token]);
}

function send(run: CallRun, frame: object) {
  if (run.socket?.readyState === WebSocket.OPEN) run.socket.send(JSON.stringify(frame));
}

function reportStats(run: CallRun) {
  send(run, { type: "sprout.audio_stats", stats: run.audio.stats() });
}

/** The call never reached the service: the assistant learns at once instead of ringing on. */
function declineUnanswered(run: CallRun) {
  if (run.incoming && !run.dialed) void api.declineIncomingCall(run.incoming).catch(() => undefined);
}

function interrupt(run: CallRun, responseId: string) {
  if (run.interruptions.has(responseId)) return;
  run.audio.setDucked(false);
  run.interruptions.add(responseId);
  for (const part of run.audio.interrupt(responseId)) {
    if (run.supportsTruncate) send(run, { type: "conversation.item.truncate", itemId: part.itemId,
      contentIndex: part.contentIndex, audioEndMs: Math.floor(part.playedMilliseconds) });
  }
}

function clearInputDeadline(run: CallRun) {
  window.clearTimeout(run.inputDeadline);
  run.inputDeadline = undefined;
}

function stopAudio(run: CallRun) {
  window.clearInterval(run.statsTimer);
  if (run.active) reportStats(run);
  run.active = false;
  window.clearTimeout(run.deadline);
  clearInputDeadline(run);
  run.audio.close();
}

function release(run: CallRun) {
  stopAudio(run);
  run.socket?.close();
}

async function controlSnapshot(action: (signal: AbortSignal) => Promise<VoiceCall>) {
  try {
    return await action(AbortSignal.timeout(controlDeadlineMs));
  } catch (error) {
    if (error instanceof APIError && error.status === 404) return null;
    return undefined;
  }
}

function settled(snapshot: VoiceCall | null | undefined) {
  return snapshot === null || snapshot?.status === "ended" || snapshot?.status === "failed";
}

export function useVoiceCall(sessionId?: string) {
  const [view, setView] = useState<CallView>({ phase: "idle" });
  const [muted, setMuted] = useState(false);
  const current = useRef<CallRun>(null);

  useEffect(() => {
    function dispose() {
      const run = current.current;
      if (!run) return;
      current.current = null;
      release(run);
      if (run.dialed) void api.endVoiceCall(run.sessionId, run.id).catch(() => undefined);
    }
    const leavePage = () => { dispose(); setView({ phase: "idle" }); };
    window.addEventListener("pagehide", leavePage);
    return () => {
      window.removeEventListener("pagehide", leavePage);
      dispose();
    };
  }, [sessionId]);

  function toggleMute() {
    const run = current.current;
    if (!run?.active) return;
    run.muted = !run.muted;
    run.audio.setMuted(run.muted);
    setMuted(run.muted);
    if (run.muted) {
      run.audio.setDucked(false);
      clearInputDeadline(run);
      setView((previous) => previous.speaking === "user" ? { phase: "active" } : previous);
    } else {
      awaitMicrophoneInput(run);
    }
  }

  async function hangUp() {
    const run = current.current;
    if (!run || run.reconciling) return;
    if (!run.dialed) {
      declineUnanswered(run);
      current.current = null;
      release(run);
      setView({ phase: "ended" });
      return;
    }
    run.endRequested = true;
    await reconcileDisconnect(run);
  }

  async function reconcileDisconnect(run: CallRun) {
    if (current.current !== run || run.reconciling) return;
    run.reconciling = true;
    stopAudio(run);
    setView({ phase: "stopping" });
    const read = () => controlSnapshot((signal) => api.voiceCall(run.sessionId, run.id, signal));
    const end = () => controlSnapshot((signal) => api.endVoiceCall(run.sessionId, run.id, signal));
    let snapshot = await (run.endRequested ? end() : read());
    if (current.current !== run) return;
    if (run.endRequested) {
      run.socket?.close();
      if (!settled(snapshot)) {
        snapshot = await read();
        // A delayed dial can still arrive after an unsuccessful end and a missing read.
        if (snapshot === null && !run.admitted) snapshot = undefined;
      }
    } else if (!settled(snapshot)) {
      snapshot = await end();
      if (current.current !== run) return;
      if (!settled(snapshot)) snapshot = await read();
    }
    if (current.current !== run) return;
    run.reconciling = false;
    if (!settled(snapshot)) {
      setView({ phase: "unconfirmed", message: "麦克风已关闭，暂时无法确认服务端通话状态。" });
      return;
    }
    current.current = null;
    if (run.endRequested) {
      setView({ phase: "ended" });
      return;
    }
    const message = snapshot?.status === "failed"
      ? callFailureMessage(snapshot.reason, run.providerFailed, "语音服务连接失败，请重试。")
      : "语音连接已断开，可以重新拨号。";
    setView({ phase: "failed", message: run.inputTimedOut && !run.providerFailed ? microphoneInputMissing : message });
  }

  function awaitMicrophoneInput(run: CallRun) {
    if (run.receivedInput || run.muted || run.providerFailed || run.inputDeadline !== undefined) return;
    run.inputDeadline = window.setTimeout(() => {
      run.inputDeadline = undefined;
      if (current.current !== run || !run.active || run.muted || run.receivedInput || run.providerFailed) return;
      run.inputTimedOut = true;
      void reconcileDisconnect(run);
    }, microphoneInputDeadlineMs);
  }

  /** Whether the service has now confirmed the end of a call it could not confirm before. */
  async function recheckEnd() {
    const run = current.current;
    if (!run) return true;
    run.endRequested = true;
    await reconcileDisconnect(run);
    return current.current !== run;
  }

  /** Dials, or answers the assistant's call `incoming`. */
  async function start(incoming?: string) {
    if (!sessionId || current.current) return;
    const unavailable = microphoneUnavailable();
    if (unavailable) {
      setView({ phase: "failed", message: unavailable });
      return;
    }

    let audio: VoiceAudio;
    try { audio = new VoiceAudio(); }
    catch (error) {
      setView({ phase: "failed", message: dialError(error) });
      return;
    }
    const run: CallRun = { audio, sessionId, id: incoming ?? newRequestID(), incoming, dialed: false, muted: false, supportsTruncate: true, interruptions: new Set() };
    current.current = run;
    setMuted(false);
    setView({ phase: "microphone" });

    function fail(message: string, settle = true) {
      if (current.current !== run) return;
      declineUnanswered(run);
      current.current = null;
      release(run);
      setView({ phase: "failed", message });
      if (settle && run.dialed) void api.endVoiceCall(run.sessionId, run.id).catch(() => undefined);
    }

    function playbackChanged(playing: boolean) {
      send(run, { type: "sprout.playback", playing });
      if (current.current === run && run.active && !playing) {
        setView((previous) => previous.speaking === "assistant" ? { phase: "active" } : previous);
      }
    }

    try {
      await audio.capture((buffer) => {
        if (current.current !== run || !run.active || run.muted) return;
        if (!run.receivedInput) {
          run.receivedInput = true;
          clearInputDeadline(run);
        }
        if (run.socket && run.socket.bufferedAmount < maxBufferedBytes) {
          send(run, { type: "input_audio_buffer.append", audio: encodePCM(buffer) });
        }
      }, () => {
        if (!run.inputTimedOut) fail("通话音频已断开，通话已停止。");
      }, playbackChanged);
      if (current.current !== run) return;
      setView({ phase: "dialing" });

      run.dialed = true;
      run.deadline = window.setTimeout(() => fail("通话连接超时，请重试。"), callDeadlineMs);
      const { call, mediaToken } = await (incoming ? api.answerIncomingCall(incoming) : api.startVoiceCall(run.sessionId, run.id));
      if (incoming) run.id = call.id;
      run.admitted = true;
      run.supportsTruncate = call.supportsTruncate !== false;
      if (run.endRequested && !incoming) return;
      if (run.endRequested || current.current !== run) {
        void api.endVoiceCall(run.sessionId, run.id).catch(() => undefined);
        return;
      }
      if (call.id !== run.id || call.sessionId !== run.sessionId || !mediaToken) {
        fail("服务未返回可用的媒体连接，请重试。");
        return;
      }
      const socket = voiceSocket(run.sessionId, run.id, mediaToken);
      run.socket = socket;
      socket.onopen = () => {
        if (socket.protocol !== voiceProtocol) fail("服务未协商可用的语音协议。");
      };
      socket.onmessage = ({ data }) => {
        if (current.current !== run || run.endRequested || typeof data !== "string") return;
        let frame: MediaFrame;
        try { frame = JSON.parse(data); } catch { return; }
        if (!frame || typeof frame.type !== "string") return;
        if (frame.type === "call.state" && frame.call?.id === run.id && frame.call.sessionId === run.sessionId) {
          if (typeof frame.call.supportsTruncate === "boolean") run.supportsTruncate = frame.call.supportsTruncate;
          if (frame.call.status === "active") {
            if (run.active || run.reconciling || run.inputTimedOut) return;
            run.active = true;
            run.statsTimer = window.setInterval(() => reportStats(run), 15_000);
            window.clearTimeout(run.deadline);
            awaitMicrophoneInput(run);
            setView({ phase: "active" });
          } else if (frame.call.status === "failed") {
            const fallback = run.inputTimedOut ? microphoneInputMissing : "服务未能建立语音连接。";
            fail(callFailureMessage(frame.call.reason, run.providerFailed, fallback), false);
          } else if (frame.call.status === "ended") {
            if (run.inputTimedOut) {
              fail(microphoneInputMissing, false);
              return;
            }
            current.current = null;
            release(run);
            setView({ phase: "ended" });
          }
        } else if (frame.type === "error" && frame.code === "provider_unavailable") {
          run.providerFailed = true;
          clearInputDeadline(run);
          stopAudio(run);
          setView((previous) => ({ ...previous, message: providerUnavailable }));
        } else if (run.active) {
          switch (frame.type) {
            case "input_audio_buffer.speech_started":
              if (!run.muted) {
                audio.setDucked(true);
                setView({ phase: "active", speaking: "user" });
              }
              break;
            case "input_audio_buffer.speech_stopped":
            case "input_audio_buffer.cleared":
              audio.setDucked(false);
              setView({ phase: "active", speaking: audio.playing ? "assistant" : undefined });
              break;
            case "sprout.interrupt":
              if (frame.responseId) interrupt(run, frame.responseId);
              break;
            case "response.done":
              // A reply the service withdrew must not keep playing from the queue.
              if (frame.response?.status === "cancelled" && frame.response.id) interrupt(run, frame.response.id);
              break;
            case "response.output_audio.delta":
              if (typeof frame.delta === "string" && frame.responseId && frame.itemId && frame.contentIndex === 0
                && !run.interruptions.has(frame.responseId)) {
                const part = { responseId: frame.responseId, itemId: frame.itemId, contentIndex: 0 };
                if (audio.play(frame.delta, part)) {
                  setView((previous) => previous.speaking === "user" ? previous : { phase: "active", speaking: "assistant" });
                }
              }
              break;
            default:
              // Media WS transcript/ASR frames are not used as a second message source;
              // persisted voice messages arrive on the session SSE stream.
              break;
          }
        }
      };
      socket.onerror = () => { /* Close handles the state snapshot and local cleanup. */ };
      socket.onclose = () => {
        if (!run.endRequested) void reconcileDisconnect(run);
      };
    } catch (error) {
      if (run.endRequested) return;
      if (current.current !== run && run.dialed) {
        void api.endVoiceCall(run.sessionId, run.id).catch(() => undefined);
        return;
      }
      fail(dialError(error, Boolean(incoming)));
    }
  }

  return { view, muted, start, hangUp, recheckEnd, toggleMute };
}
