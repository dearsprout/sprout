import { useEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { IncomingCall } from "@/client/api";
import { hasMultiplexedStreams } from "@/client/live-transport";
import { streamIncomingCalls } from "@/client/streams";
import { glassSurface } from "@/components/ui/glass";
import { PhoneDownIcon, PhoneIcon } from "@/components/ui/phone-icon";
import { cn } from "@/lib/utils";
import { microphoneUnavailable } from "./capabilities";

const retryDelayMs = 5_000;
const pollIntervalMs = 2_000;

/** A call the user accepted, until the chat's header has joined it. */
export type AnsweredCall = { id: string; sessionId: string };

function rings(call: IncomingCall) {
  return call.status === "ringing" && Date.parse(call.expiresAt) > Date.now();
}

/**
 * The assistant's calls while this page is visible. The open stream tells the service the page can answer, so it stays
 * closed where a call could not work anyway: without a microphone, or over HTTP/1.1, whose few connections it would use up.
 */
export function useIncomingCall(enabled: boolean) {
  const [call, setCall] = useState<IncomingCall>();
  const current = useRef(call);
  current.current = call;

  useEffect(() => {
    if (!enabled || !hasMultiplexedStreams() || microphoneUnavailable()) return;
    let after: number | undefined;
    let opening: AbortController | undefined;
    let close: (() => void) | undefined;
    let retry: number | undefined;

    function stop() {
      window.clearTimeout(retry);
      opening?.abort();
      opening = undefined;
      close?.();
      close = undefined;
    }
    /** An event only announces a call; the service says whether it still rings. */
    async function read(id: string) {
      try {
        const next = await api.incomingCall(id);
        if (rings(next)) { if (!current.current) setCall(next); }
        else setCall((shown) => shown?.id === id ? undefined : shown);
      } catch { /* The next event or poll reads it again. */ }
    }
    async function listen() {
      stop();
      if (document.hidden) return;
      const request = opening = new AbortController();
      try {
        after ??= await api.panelSeq(request.signal);
        if (request.signal.aborted) return;
        close = streamIncomingCalls(after, (id, seq) => { after = seq; void read(id); }, () => {
          after = undefined;
          stop();
          retry = window.setTimeout(() => void listen(), retryDelayMs);
        });
      } catch {
        if (!request.signal.aborted) retry = window.setTimeout(() => void listen(), retryDelayMs);
      }
    }
    const changed = () => void listen();
    changed();
    document.addEventListener("visibilitychange", changed);
    return () => {
      document.removeEventListener("visibilitychange", changed);
      stop();
    };
  }, [enabled]);

  // Answered or declined elsewhere, withdrawn or expired: also seen while the stream reconnects.
  const id = call?.id;
  useEffect(() => {
    if (!id) return;
    const timer = window.setInterval(() => {
      api.incomingCall(id).then(rings, (error: unknown) => {
        if (error instanceof APIError && error.status === 404) return false;
        return Boolean(current.current && rings(current.current));
      }).then((ringing) => { if (!ringing) setCall((shown) => shown?.id === id ? undefined : shown); });
    }, pollIntervalMs);
    const silence = ring();
    return () => { window.clearInterval(timer); silence(); };
  }, [id]);

  return {
    call,
    /** Takes the call off the screen and returns what the chat needs to join it. */
    accept(): AnsweredCall | undefined {
      setCall(undefined);
      return call && { id: call.id, sessionId: call.sessionId };
    },
    decline() {
      setCall(undefined);
      if (call) void api.declineIncomingCall(call.id).catch(() => undefined);
    },
  };
}

/** Two soft notes every three seconds. The browser keeps it silent until the page has been clicked once. */
function ring() {
  let audio: AudioContext;
  try { audio = new AudioContext(); } catch { return () => {}; }
  function play() {
    [659, 880].forEach((frequency, index) => {
      const start = audio.currentTime + index * 0.22;
      const tone = new OscillatorNode(audio, { frequency });
      const gain = new GainNode(audio, { gain: 0 });
      gain.gain.linearRampToValueAtTime(0.12, start + 0.03);
      gain.gain.linearRampToValueAtTime(0, start + 0.9);
      tone.connect(gain).connect(audio.destination);
      tone.start(start);
      tone.stop(start + 1);
    });
  }
  const again = () => { if (audio.state === "running") play(); };
  again();
  const timer = window.setInterval(again, 3_000);
  return () => { window.clearInterval(timer); void audio.close(); };
}

export function IncomingCallCard({ call, name, avatar, accept, decline }: {
  call: IncomingCall; name: string; avatar: React.ReactNode; accept: () => void; decline: () => void;
}) {
  const button = "grid size-11 shrink-0 place-items-center rounded-full text-white touch-manipulation active:opacity-70";
  return <section role="alertdialog" aria-label={`${name}来电`} aria-describedby="incoming-call-reason" data-testid="incoming-call"
    className={cn(glassSurface, "fixed inset-x-3 top-[calc(var(--top-inset,0px)+10px)] z-[95] mx-auto flex max-w-[400px] items-center gap-3 rounded-[28px] bg-white/92 p-3 shadow-xl md:start-auto md:end-4 md:mx-0 md:w-[380px] dark:bg-[#262626]/95 motion-safe:animate-[sprout-toast-in_200ms_ease-out]")}>
    <div className="size-11 shrink-0 overflow-hidden rounded-full">{avatar}</div>
    <div className="min-w-0 flex-1">
      <h2 className="truncate text-[17px] leading-[22px] font-semibold">{name}来电</h2>
      <p id="incoming-call-reason" className="line-clamp-2 text-[15px] leading-5 text-[#676c6c] wrap-anywhere dark:text-[#adadad]">{call.reason}</p>
    </div>
    <button type="button" aria-label="拒接" className={cn(button, "bg-[#d92d43]")} onClick={decline}><PhoneDownIcon className="size-6" /></button>
    <button type="button" aria-label="接听" autoFocus className={cn(button, "bg-[#1f9d55]")} onClick={accept}><PhoneIcon className="size-6" /></button>
  </section>;
}
