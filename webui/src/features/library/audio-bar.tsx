import { LoaderCircle } from "lucide-react";
import { api } from "@/client/api";
import type { Artifact } from "@/client/api";
import { cn } from "@/lib/utils";
import { clock, seekAudio, toggleAudio, useAudio, useWaveform, waveBars } from "@/lib/audio-player";

const flat = Array<number>(waveBars).fill(0);

/** Play and pause as solid shapes, which the outlined icon set does not have. */
export function AudioToggleIcon({ playing, loading, size }: { playing: boolean; loading: boolean; size: number }) {
  if (loading) return <LoaderCircle aria-hidden="true" style={{ width: size, height: size }} className="motion-safe:animate-spin" />;
  return <svg aria-hidden="true" viewBox="0 0 17 19" width={size * 17 / 19} height={size} fill="currentColor">
    {playing ? <><rect x="0" width="5.6" height="19" rx="1.1" /><rect x="8.8" width="5.6" height="19" rx="1.1" /></>
      : <path d="M0 1.5C0 .35 1.2-.35 2.2.2l14 8c1 .57 1 2.03 0 2.6l-14 8C1.2 19.35 0 18.65 0 17.5Z" />}
  </svg>;
}

/**
 * An audio attachment: play or pause, a waveform that is also the position, and the time. Sharing is in the message
 * menu. As iOS `AudioBubble`: 64 px tall, 383 px wide, 33 bars.
 */
export function AudioBar({ item, sessionID, radius, fill, messageID }: { item: Artifact; sessionID: string; radius: string; fill?: string; messageID?: string }) {
  const url = api.artifactURL(sessionID, item.id);
  const audio = useAudio(url);
  const wave = useWaveform(url, item.size);
  const track = { id: item.id, name: item.name, messageID };
  const duration = audio.duration ?? (item.durationMs ? item.durationMs / 1000 : wave?.duration);
  const begun = audio.playing || audio.time > 0;
  const share = begun && duration ? Math.min(audio.time / duration, 1) : 0;
  const bars = (wave?.peaks ?? flat).map((peak, index) => <span key={index} style={{ height: 3.8 + peak * 24.2 }} className="w-[3.8px] shrink-0 rounded-full bg-current" />);
  const line = "absolute inset-0 flex items-center justify-between";
  return <div data-audio={item.id} role="group" aria-label={`音频 ${item.name}`} title={item.name} style={{ borderRadius: radius, backgroundColor: fill }}
    className={cn("flex h-16 w-[383px] max-w-full min-w-0 items-center text-[#111112] dark:text-[#f4f4f4]", !fill && "bg-black/5 dark:bg-white/10")}>
    <button type="button" data-keep-composer-focused aria-label={audio.playing ? "暂停" : "播放"} onClick={() => toggleAudio(url, track)}
      className="flex h-full w-[51.5px] shrink-0 items-center ps-[20.5px] focus-visible:outline-2 focus-visible:-outline-offset-4 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400">
      <AudioToggleIcon playing={audio.playing} loading={audio.loading} size={19} />
    </button>
    {audio.failed || wave?.missing ? <span role="status" className="min-w-0 flex-1 truncate pe-4 text-[13px]">{wave?.missing ? "文件已丢失" : "无法播放，可以分享后用其他应用打开"}</span> : <>
      <div className="relative h-11 min-w-0 flex-1 has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-sky-700 dark:has-[:focus-visible]:outline-sky-400">
        <div aria-hidden="true" className={cn(line, "opacity-29")}>{bars}</div>
        <div aria-hidden="true" style={{ clipPath: `inset(0 ${(1 - share) * 100}% 0 0)` }} className={line}>{bars}</div>
        <input type="range" data-keep-composer-focused aria-label="播放位置" aria-valuetext={`${clock(audio.time)}，共 ${clock(duration)}`} disabled={!duration}
          min={0} max={duration ?? 1} step="any" value={Math.min(audio.time, duration ?? 1)} onChange={(event) => seekAudio(url, event.currentTarget.valueAsNumber, track)}
          className="absolute inset-0 m-0 size-full cursor-pointer opacity-0 disabled:cursor-default" />
      </div>
      <span className="min-w-[72px] shrink-0 pe-[21.5px] text-right text-[13px] tabular-nums opacity-80">{clock(begun ? audio.time : duration)}</span>
    </>}
  </div>;
}
