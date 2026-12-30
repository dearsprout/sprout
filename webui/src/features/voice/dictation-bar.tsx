import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import type { useDictation } from "./dictation";
import type { SpeechMeter } from "./speech-meter";
import { Glyph } from "@/components/ui/glyph";
import { cn } from "@/lib/utils";

/**
 * The phone composer while it records (iOS `Composer.recordingLevels`): the bin, elapsed time, the level waveform
 * gliding in from the right, stop and send. Stopping keeps the time and the waveform in place and turns the square into
 * a spinner until the words arrive. After a tap on send the composer itself is back, with a spinner in its send button.
 */
export function DictationBar({ dictation, discard, sendIcon, sendColors }: {
  dictation: ReturnType<typeof useDictation>;
  discard: () => void;
  sendIcon: ReactNode;
  sendColors: { background: string; foreground: string };
}) {
  const { phase } = dictation;
  const recording = phase === "recording";
  // 32 px circles in 42 px targets, where the composer's own buttons sit.
  const target = "grid h-[42px] w-[38px] shrink-0 place-items-center touch-manipulation active:opacity-60";
  const pop = "motion-safe:animate-[sprout-pop-in_220ms_cubic-bezier(0.3,1.4,0.5,1)]";
  return (
    <div data-testid="composer-dictation-bar" data-dictation={phase}
      className="flex h-[43.5px] items-center pe-px motion-safe:animate-[sprout-fade-in_200ms_ease-out]">
      <button type="button" className={cn(target, "w-[34px] text-[#101010] dark:text-[#f4f4f4]")} onClick={discard}
        aria-label="取消录音" data-testid="composer-dictation-discard">
        <Glyph name="trash" size={24} />
      </button>
      <DictationTimer startedAt={dictation.startedAt} running={recording} />
      <DictationWaveform meter={dictation.meter} active={recording} />
      {phase === "starting" ? <span role="status" aria-label="正在开始录音" className={cn(target, "text-[#141414] dark:text-[#f2f2f2]")}><DictationSpinner /></span> : <>
        <button type="button" className={cn(target, pop)} disabled={!recording} onClick={dictation.stop}
          aria-label={recording ? "停止录音" : "正在识别"} data-testid="composer-dictation-stop">
          <span className="grid size-8 place-items-center rounded-full bg-[#e4e4e7] text-[#141414] dark:bg-[#3a3a3d] dark:text-[#f2f2f2]">
            {recording ? <span aria-hidden="true" className="size-3 rounded-[3px] bg-current" /> : <DictationSpinner />}
          </span>
        </button>
        <button type="button" className={target} onClick={dictation.finishAndSend} aria-label="发送消息" data-testid="composer-dictation-send">
          <span className="grid size-8 place-items-center rounded-full" style={{ backgroundColor: sendColors.background, color: sendColors.foreground }}>
            {sendIcon}
          </span>
        </button>
      </>}
    </div>
  );
}

export function DictationSpinner() {
  return <svg aria-hidden="true" viewBox="0 0 18 18" className="size-[18px] motion-safe:animate-spin">
    <circle cx="9" cy="9" r="7.8" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" pathLength={100} strokeDasharray="60 100" />
  </svg>;
}

function DictationTimer({ startedAt, running }: { startedAt?: number; running: boolean }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!running) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 250);
    return () => window.clearInterval(timer);
  }, [running]);
  const seconds = startedAt === undefined ? 0 : Math.max(0, Math.floor((now - startedAt) / 1000));
  return <span data-testid="composer-dictation-timer"
    className={cn("ps-1 text-[17px] text-[#6c6c70] tabular-nums motion-safe:transition-opacity motion-safe:duration-200 dark:text-[#adadad]", startedAt === undefined && "opacity-60")}>
    {Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, "0")}
  </span>;
}

/** 3 px bars on an 8 px pitch, placed by age on every frame so the row glides instead of stepping. A new bar fades in; the last frame stays when recording stops. */
function DictationWaveform({ meter, active }: { meter?: SpeechMeter; active: boolean }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const element = canvas.current;
    const graphics = element?.getContext("2d");
    if (!element || !graphics || !meter || !active) return;
    let frame = 0;
    const draw = () => {
      frame = requestAnimationFrame(draw);
      const scale = window.devicePixelRatio || 1;
      const { clientWidth: width, clientHeight: height } = element;
      if (element.width !== Math.round(width * scale)) element.width = Math.round(width * scale);
      if (element.height !== Math.round(height * scale)) element.height = Math.round(height * scale);
      graphics.setTransform(scale, 0, 0, scale, 0, 0);
      graphics.clearRect(0, 0, width, height);
      graphics.fillStyle = getComputedStyle(element).color;
      const now = performance.now();
      for (let index = meter.bars.length - 1; index >= 0; index--) {
        const bar = meter.bars[index];
        const age = Math.max(0, now - bar.time);
        const x = width - 3 - age * 0.08;
        if (x < -3) break;
        const size = 7 + bar.level * (height - 7);
        graphics.globalAlpha = Math.min(1, 0.15 + age / 150);
        graphics.beginPath();
        graphics.roundRect(x, (height - size) / 2, 3, size, 1.5);
        graphics.fill();
      }
    };
    draw();
    return () => cancelAnimationFrame(frame);
  }, [meter, active]);
  return <canvas ref={canvas} aria-hidden="true" data-testid="composer-dictation-waveform"
    className="ms-3 me-1.5 h-6 w-0 min-w-0 flex-1 text-[#101010] dark:text-[#f4f4f4]" />;
}
