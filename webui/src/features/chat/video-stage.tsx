import { Pause, Play, Volume2, VolumeX } from "@/components/ui/icons";
import { useEffect, useRef, useState } from "react";
import type { PointerEvent as ReactPointerEvent, RefObject } from "react";
import { cn } from "@/lib/utils";

export const frameCount = 12;
const glassRound = "grid place-items-center rounded-full border border-white/20 bg-black/35 text-white backdrop-blur-md";

/** “0:02”, the form of a video's length and moments. */
export function clock(seconds: number) {
  const whole = Math.max(0, Math.floor(seconds));
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
}

/** The moment a still of the strip stands for, and the still a moment belongs to. */
export function frameTime(index: number, duration: number) {
  return (index + 0.5) / frameCount * duration;
}
export function frameIndex(time: number, duration: number) {
  return duration > 0 ? Math.min(frameCount - 1, Math.max(0, Math.floor(time / duration * frameCount))) : 0;
}

/**
 * What lies on a video (iOS `videoControls`). The play mark only shows the state: the picture under it takes the tap,
 * so a swipe can start there too.
 */
export function VideoControls({ video, muted, setMuted, whole }: {
  video: RefObject<HTMLVideoElement | null>; muted: boolean; setMuted: (muted: boolean) => void;
  /** Only the sound button is left while a change is described. */
  whole: boolean;
}) {
  const [playing, setPlaying] = useState(false);
  const [ready, setReady] = useState(false);
  const track = useRef<HTMLDivElement>(null);
  const line = useRef<HTMLSpanElement>(null);
  const knob = useRef<HTMLSpanElement>(null);
  const resumes = useRef<boolean>(undefined);

  const show = () => {
    const node = video.current;
    const share = node?.duration ? Math.min(1, node.currentTime / node.duration) : 0;
    if (line.current) line.current.style.width = `${share * 100}%`;
    if (knob.current) knob.current.style.left = `${share * 100}%`;
    track.current?.setAttribute("aria-valuenow", String(Math.round(share * 100)));
  };

  useEffect(() => {
    const node = video.current;
    if (!node) return;
    let frame = 0;
    const tick = () => { show(); frame = requestAnimationFrame(tick); };
    const read = () => {
      setPlaying(!node.paused);
      setReady(node.readyState >= 2);
      cancelAnimationFrame(frame);
      if (node.paused) show(); else tick();
    };
    const events = ["play", "pause", "seeked", "loadeddata", "canplay"];
    events.forEach((name) => node.addEventListener(name, read));
    read();
    return () => { cancelAnimationFrame(frame); events.forEach((name) => node.removeEventListener(name, read)); };
  }, [video, whole]);

  function seek(share: number) {
    const node = video.current;
    if (!node?.duration) return;
    node.currentTime = Math.min(1, Math.max(0, share)) * node.duration;
    show();
  }
  function scrub(event: ReactPointerEvent<HTMLDivElement>) {
    const bounds = track.current!.getBoundingClientRect();
    seek((event.clientX - bounds.left) / Math.max(bounds.width, 1));
  }
  function release() {
    if (resumes.current) void video.current?.play().catch(() => undefined);
    resumes.current = undefined;
  }

  const mute = <button type="button" aria-label={muted ? "打开声音" : "静音"} className="grid size-11 shrink-0 place-items-center" onClick={() => setMuted(!muted)}>
    <span className={cn(glassRound, "size-8")}>{muted ? <VolumeX aria-hidden="true" className="size-4" /> : <Volume2 aria-hidden="true" className="size-4" />}</span>
  </button>;
  if (!whole) return <div className="absolute end-1 bottom-1">{mute}</div>;
  return <>
    <div aria-hidden="true" className="pointer-events-none absolute inset-x-0 bottom-0 h-[90px] max-h-full rounded-b-[inherit] bg-linear-to-t from-black/40 to-transparent" />
    <button type="button" aria-label={playing ? "暂停" : "播放"} className={cn(ready ? glassRound : "grid place-items-center", "pointer-events-none absolute top-1/2 left-1/2 size-14 -translate-1/2")}
      onClick={() => toggleVideo(video.current)}>
      {!ready ? <svg aria-hidden="true" viewBox="0 0 34 34" className="size-[34px] animate-spin text-white [animation-duration:900ms]">
          <circle cx="17" cy="17" r="14.25" fill="none" stroke="currentColor" strokeWidth="5.5" strokeLinecap="round" pathLength="100" strokeDasharray="69 31" />
        </svg>
        : playing ? <Pause aria-hidden="true" className="size-6 fill-current" strokeWidth={0} /> : <Play aria-hidden="true" className="ms-0.5 size-6 fill-current" strokeWidth={0} />}
    </button>
    <div className="absolute inset-x-0 bottom-3 flex items-center gap-1 ps-4 pe-1">
      <div data-hero-chrome="" role="slider" tabIndex={0} aria-label="播放进度" aria-valuemin={0} aria-valuemax={100} aria-valuenow={0}
        className="group flex h-11 min-w-0 flex-1 touch-none items-center"
        onKeyDown={(event) => {
          const step = event.key === "ArrowRight" ? 1 : event.key === "ArrowLeft" ? -1 : 0;
          const node = video.current;
          if (step && node?.duration) { event.preventDefault(); seek((node.currentTime + step) / node.duration); }
        }}
        onPointerDown={(event) => {
          event.currentTarget.setPointerCapture(event.pointerId);
          resumes.current = !video.current?.paused;
          video.current?.pause();
          scrub(event);
        }}
        onPointerMove={(event) => { if (resumes.current !== undefined) scrub(event); }}
        onPointerUp={release} onPointerCancel={release}>
        <div ref={track} className="relative h-0.5 w-full rounded-full bg-white/35">
          <span ref={line} className="absolute inset-y-0 start-0 rounded-full bg-white" />
          <span ref={knob} className="absolute top-1/2 size-2 -translate-1/2 rounded-full bg-white transition-[width,height] group-active:size-3.5" />
        </div>
      </div>
      {mute}
    </div>
  </>;
}

export function toggleVideo(node: HTMLVideoElement | null) {
  if (node?.paused) void node.play().catch(() => undefined);
  else node?.pause();
}

/** Small stills of a video, evenly spaced, drawn from a copy that is never shown. */
export function useVideoFrames(source: string, active: boolean) {
  const [frames, setFrames] = useState<{ source: string; images: string[] }>({ source, images: [] });
  const done = frames.source === source && frames.images.length === frameCount;
  useEffect(() => {
    if (!active || done) return;
    let live = true;
    const node = document.createElement("video");
    node.muted = true;
    node.playsInline = true;
    node.preload = "auto";
    const next = (name: string) => new Promise<void>((resolve, reject) => {
      const timer = window.setTimeout(reject, 8000);
      node.addEventListener(name, () => { window.clearTimeout(timer); resolve(); }, { once: true });
      node.addEventListener("error", () => { window.clearTimeout(timer); reject(); }, { once: true });
    });
    void (async () => {
      const loaded = next("loadeddata");
      node.src = source;
      node.load();
      await loaded;
      const canvas = document.createElement("canvas");
      canvas.height = 112;
      canvas.width = Math.max(1, Math.round(112 * node.videoWidth / Math.max(node.videoHeight, 1)));
      const images: string[] = [];
      for (let index = 0; index < frameCount && live; index++) {
        const seeked = next("seeked");
        node.currentTime = frameTime(index, node.duration);
        await seeked;
        canvas.getContext("2d")!.drawImage(node, 0, 0, canvas.width, canvas.height);
        images.push(canvas.toDataURL("image/jpeg", 0.7));
        if (live) setFrames({ source, images: [...images] });
      }
    })().catch(() => undefined);
    return () => { live = false; node.removeAttribute("src"); node.load(); };
  }, [source, active, done]);
  return frames.source === source ? frames.images : [];
}

/** The stills side by side; a tap or a drag chooses one. Comments show their number above their moment. */
export function FrameStrip({ frames, selected, select, marks, edit }: {
  frames: string[]; selected: number; select: (index: number) => void;
  marks: { id: number; frame: number; text: string }[]; edit: (id: number) => void;
}) {
  const choose = (event: ReactPointerEvent<HTMLDivElement>) => {
    const bounds = event.currentTarget.getBoundingClientRect();
    const index = Math.min(frameCount - 1, Math.max(0, Math.floor((event.clientX - bounds.left) / Math.max(bounds.width, 1) * frameCount)));
    if (index !== selected) select(index);
  };
  return <div className={cn("relative mb-4", marks.length > 0 && "pt-[34px]")}>
    {marks.map((mark, index) => <button key={mark.id} type="button" aria-label={`第 ${index + 1} 条评论：${mark.text.trim()}`} onClick={() => edit(mark.id)}
      style={{ left: `${(mark.frame + 0.5) / frameCount * 100}%` }} className="absolute top-0 grid h-8 w-9 -translate-x-1/2 place-items-center">
      <span className="grid size-6 place-items-center rounded-full border-2 border-white bg-black text-[13px] leading-none font-semibold text-white">{index + 1}</span>
    </button>)}
    <div role="slider" tabIndex={0} aria-label="关键帧" aria-valuemin={1} aria-valuemax={frameCount} aria-valuenow={selected + 1} className="relative flex h-14 touch-none"
      onKeyDown={(event) => {
        const step = event.key === "ArrowRight" ? 1 : event.key === "ArrowLeft" ? -1 : 0;
        if (step) { event.preventDefault(); select(Math.min(frameCount - 1, Math.max(0, selected + step))); }
      }}
      onPointerDown={(event) => { event.currentTarget.setPointerCapture(event.pointerId); choose(event); }}
      onPointerMove={(event) => { if (event.currentTarget.hasPointerCapture(event.pointerId)) choose(event); }}>
      {Array.from({ length: frameCount }, (_, index) => <span key={index} className="h-full min-w-0 flex-1 overflow-hidden bg-[#292929] first:rounded-s-[6px] last:rounded-e-[6px]">
        {frames[index] && <img src={frames[index]} alt="" draggable={false} className="size-full object-cover" />}
      </span>)}
      <span aria-hidden="true" style={{ left: `calc(${selected / frameCount * 100}% - 2px)`, width: `calc(${100 / frameCount}% + 4px)` }}
        className="pointer-events-none absolute -inset-y-0.5 rounded-[5px] border-[3px] border-[#ffc93c]" />
    </div>
  </div>;
}
