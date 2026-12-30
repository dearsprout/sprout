import { useEffect, useState } from "react";
import type { RefObject } from "react";
import { RotateCcw, RotateCw } from "lucide-react";
import type { Identity } from "@/client/api";
import { AvatarPortrait } from "@/features/identity/portrait";
import { AudioToggleIcon } from "@/features/library/audio-bar";
import { seekAudio, toggleAudio, useCurrentAudio } from "@/lib/audio-player";

/** Whether the bar of this audio shows inside the transcript; a row far away is not mounted at all. */
function useBarInView(panel: RefObject<HTMLElement | null>, id?: string) {
  const [inView, setInView] = useState(true);
  useEffect(() => {
    const scroller = panel.current;
    if (!scroller || !id) { setInView(true); return; }
    const check = () => {
      const bar = scroller.querySelector(`[data-audio="${CSS.escape(id)}"]`)?.getBoundingClientRect();
      const area = scroller.getBoundingClientRect();
      const top = area.top + (parseFloat(getComputedStyle(scroller.firstElementChild ?? scroller).paddingTop) || 0);
      setInView(Boolean(bar && Math.min(bar.bottom, area.bottom) - Math.max(bar.top, top) >= 22));
    };
    check();
    scroller.addEventListener("scroll", check, { passive: true });
    window.addEventListener("resize", check);
    // Rows that come and go move the bar without a scroll.
    const clock = window.setInterval(check, 500);
    return () => { scroller.removeEventListener("scroll", check); window.removeEventListener("resize", check); window.clearInterval(clock); };
  }, [panel, id]);
  return inView;
}

/** What plays while its message is scrolled away, as iOS `FloatingAudioPlayer`: 15 seconds back or on, a tap goes to the message. */
export function FloatingAudio({ panel, identity, mobile, open }: { panel: RefObject<HTMLElement | null>; identity: Identity; mobile: boolean; open: (messageID: string) => void }) {
  const audio = useCurrentAudio();
  const { url, track, duration } = audio;
  const underway = Boolean(url && track?.messageID && !audio.failed && (audio.playing || audio.loading || audio.time > 0));
  const inView = useBarInView(panel, underway ? track?.id : undefined);
  if (!underway || inView || !url || !track?.messageID) return null;
  const { messageID } = track;
  const skip = (seconds: number) => { if (duration) seekAudio(url, Math.min(Math.max(audio.time + seconds, 0), duration)); };
  const control = "relative grid h-full w-[46px] shrink-0 place-items-center focus-visible:outline-2 focus-visible:-outline-offset-4 focus-visible:outline-sky-700 disabled:opacity-40 dark:focus-visible:outline-sky-400";
  return <div style={{ top: mobile ? "calc(var(--top-inset) + var(--sprout-chat-header-offset, 112px))" : "calc(var(--sprout-chat-header-offset, 72px) + 24px)" }}
    className="pointer-events-none absolute inset-x-0 z-10 mx-auto w-full max-w-3xl px-4 md:px-6">
    <div role="group" aria-label={`正在播放 ${track.name}`} data-testid="floating-audio" className="pointer-events-auto relative flex h-[72px] items-center overflow-hidden rounded-3xl border-[0.5px] border-black/20 bg-white/70 bg-clip-padding pe-1 text-[#111112] shadow-[inset_0_1px_1.5px_#ffffff,0_4px_18px_#0000001f] backdrop-blur-xl motion-safe:animate-in motion-safe:fade-in dark:border-white/20 dark:bg-[#262626]/75 dark:text-[#f4f4f4] dark:shadow-[0_4px_18px_#00000066]">
      <button type="button" data-keep-composer-focused onClick={() => open(messageID)} aria-label={`回到消息：${track.name}`}
        className="flex h-full min-w-0 flex-1 items-center gap-2 ps-2 text-start focus-visible:outline-2 focus-visible:-outline-offset-4 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400">
        <span className="size-9 shrink-0 overflow-hidden rounded-[10px] bg-white"><AvatarPortrait avatar={identity.avatar} still className="size-full" /></span>
        <span className="min-w-0">
          <span className="block truncate text-[15px] leading-[18px] font-medium">{track.name.replace(/\.[^.]+$/, "")}</span>
          <span className="block truncate text-[13px] leading-4 opacity-64">{identity.name}</span>
        </span>
      </button>
      <button type="button" data-keep-composer-focused className={control} disabled={!duration} aria-label="后退 15 秒" onClick={() => skip(-15)}><Skip back /></button>
      <button type="button" data-keep-composer-focused className={control} aria-label={audio.playing ? "暂停" : "播放"} onClick={() => toggleAudio(url)}>
        <AudioToggleIcon playing={audio.playing} loading={audio.loading} size={20} />
      </button>
      <button type="button" data-keep-composer-focused className={control} disabled={!duration} aria-label="前进 15 秒" onClick={() => skip(15)}><Skip /></button>
      <span aria-hidden="true" className="pointer-events-none absolute inset-x-0 bottom-0 h-[3px] bg-current/5">
        <span style={{ width: `${duration ? Math.min(audio.time / duration, 1) * 100 : 0}%` }} className="block h-full bg-[#0264d4] dark:bg-[#1493ff]" />
      </span>
    </div>
  </div>;
}

function Skip({ back }: { back?: boolean }) {
  const Icon = back ? RotateCcw : RotateCw;
  return <><Icon aria-hidden="true" className="size-[25px]" strokeWidth={2} /><span aria-hidden="true" className="absolute inset-0 grid place-items-center text-[8px] leading-none font-bold">15</span></>;
}
