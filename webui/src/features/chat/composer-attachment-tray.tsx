import { LoaderCircle } from "lucide-react";
import { Play, RotateCw } from "@/components/ui/icons";
import { useState } from "react";
import { api } from "@/client/api";
import type { Artifact } from "@/client/api";
import { Glyph } from "@/components/ui/glyph";
import { KeptPicture } from "@/components/ui/kept-picture";
import { cn } from "@/lib/utils";
import { sentPictures } from "./composer-attachments";
import type { ComposerAttachment } from "./composer-attachments";
import { clock } from "./video-stage";
import { videoBubbleSize } from "./virtual-window";

/**
 * iOS `ComposerAttachmentTile`: 88 px squares in a row above the text, inside the same glass. A tile is grey while its
 * picture is prepared and dimmed while it uploads; a video shows its length; a failed upload is retried by tapping it.
 */
export function ComposerAttachmentTray({ items, notice, retry, remove }: {
  items: readonly ComposerAttachment[]; notice?: string; retry: (id: string) => void; remove: (id: string) => void;
}) {
  return <div className="flex min-w-0 flex-col gap-1.5" data-testid="composer-attachments">
    <ul aria-label="待发送附件" className="flex min-w-0 gap-2 overflow-x-auto overscroll-x-contain px-[3px] pt-[7px] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
      {items.map((item) => {
        const label = item.video ? "视频附件" : "图片附件";
        const working = !item.uploadID && !item.failed;
        return <li key={item.id} aria-label={label} aria-busy={working}
          className="relative size-[88px] shrink-0 motion-safe:transition-[scale,opacity] motion-safe:duration-200 starting:scale-85 starting:opacity-0">
          <span className="absolute inset-0 grid place-items-center overflow-hidden rounded-[18px] bg-[#a4a4a8] text-white dark:bg-[#4a4a4e]">
            {item.preview && <img src={item.preview} alt="" draggable={false} className="absolute inset-0 size-full object-cover" />}
            {working && <span role="status" className={cn("absolute inset-0 grid place-items-center", item.preview && "bg-black/30")}>
              <LoaderCircle aria-hidden="true" className="size-6 motion-safe:animate-spin" strokeWidth={2.4} />
              <span className="sr-only">正在处理</span>
            </span>}
            {item.uploadID && item.duration !== undefined && <VideoLength seconds={item.duration} className="end-2 bottom-2" />}
          </span>
          {item.failed && <button type="button" aria-label={`${label}上传失败，轻点重试`} onClick={() => retry(item.id)}
            className="absolute inset-0 grid place-items-center rounded-[18px] bg-black/45 text-white">
            <RotateCw aria-hidden="true" className="size-5" strokeWidth={2.4} />
          </button>}
          {/* A 24 px mark, 4 px inside the corner, in a 32 px target. */}
          <button type="button" aria-label="移除附件" onClick={() => remove(item.id)} className="absolute end-0 top-0 grid size-8 place-items-center">
            <span aria-hidden="true" className="grid size-6 place-items-center rounded-full bg-black/62 text-white"><Glyph name="close" size={12} weight="semibold" /></span>
          </button>
        </li>;
      })}
    </ul>
    {notice && <p className="px-1.5 text-xs text-stone-600 dark:text-[#adadad]">{notice}</p>}
  </div>;
}

/** A video's length in the bottom corner of its picture, on a soft shade. */
function VideoLength({ seconds, className }: { seconds: number; className: string }) {
  return <span aria-hidden="true" className="pointer-events-none absolute inset-0 bg-linear-to-t from-black/40 to-transparent to-35% text-[12px] leading-4 font-medium text-white tabular-nums">
    <span className={cn("absolute", className)}>{clock(Math.max(1, seconds))}</span>
  </span>;
}

/**
 * iOS `ChatMediaBubble`: a picture as a 218 px square, cropped to fill, or a video in its own proportions with a light
 * play mark and its length, both with the bubble group's corners.
 */
export function SentMedia({ item, sessionID, radius, onOpen }: { item: Artifact; sessionID: string; radius: string; onOpen: () => void }) {
  const [failed, setFailed] = useState(false);
  const sending = item.localPreview !== undefined;
  const video = item.mediaType.startsWith("video/");
  const local = sending ? item.localPreview : sentPictures.get(item.id);
  const stored = sending || failed ? undefined
    : video ? item.hasThumbnail ? api.artifactURL(sessionID, item.id, true) : undefined : api.artifactURL(sessionID, item.id);
  // The picture sent from this page is already the size of the bubble.
  const picture = local || stored;
  const size = video ? videoBubbleSize(item) : { width: 218, height: 218 };
  return <button type="button" disabled={sending} onClick={onOpen} data-attachment={item.id} data-keep-composer-focused
    aria-label={sending ? "正在发送附件" : `${video ? "视频" : "图片"} ${item.name}`} style={{ borderRadius: radius, width: size.width, aspectRatio: `${size.width} / ${size.height}` }}
    onMouseDown={(event) => { if (event.button === 0) event.preventDefault(); }}
    className="relative grid max-w-full place-items-center overflow-hidden bg-[#eaeaec] focus-visible:outline-2 focus-visible:outline-sky-700 dark:bg-[#2c2c2e] dark:focus-visible:outline-sky-400">
    {picture && <KeptPicture src={picture} onError={() => { if (picture === stored) setFailed(true); }} className={cn("absolute inset-0", sending && "opacity-60")} />}
    {video && item.durationMs !== undefined && <VideoLength seconds={item.durationMs / 1000} className="end-3 bottom-3" />}
    {video && <span aria-hidden="true" className="relative grid size-11 place-items-center rounded-full border border-white/45 bg-white/55 text-[#141414] backdrop-blur-md">
      <Play className="ms-0.5 size-[18px]" fill="currentColor" strokeWidth={0} />
    </span>}
  </button>;
}
