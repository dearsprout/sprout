import { DropdownMenu } from "radix-ui";
import { useEffect, useRef, useState } from "react";
import { api } from "@/client/api";
import type { Artifact } from "@/client/api";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { desktopMenuDanger, desktopMenuPanel, desktopMenuRow, desktopMenuRule } from "@/components/ui/desktop-menu";
import { Glyph } from "@/components/ui/glyph";
import { ImageHero } from "@/components/ui/image-hero";
import { canDownload } from "@/lib/download-file";
import { cn } from "@/lib/utils";
import type { MediaActions } from "./media-actions";
import { VideoThumbnail } from "./video-thumbnail";

const isVideo = (item: Artifact) => item.mediaType === "video/mp4";
const round = "grid size-9 shrink-0 place-items-center rounded-full bg-white/12 text-white outline-none hover:bg-white/20 focus-visible:ring-2 focus-visible:ring-white";
/** Stands for a video that has no picture. */
const blank = ({ width, height }: Artifact) => "data:image/svg+xml," + encodeURIComponent(
  `<svg xmlns="http://www.w3.org/2000/svg" width="${width || 640}" height="${height || 360}"><rect width="100%" height="100%" fill="#1f1f1f"/></svg>`);

/**
 * The desktop's view of the library's pictures and videos: one lies on black, with its menu and 关闭 at the top right and
 * all the others as small pictures down the right side. The arrow keys turn to the one before or after; a press beside
 * the picture closes.
 */
export function MediaViewer({ items, opened, sessionID, actions, onClosed }: {
  items: Artifact[]; opened: Artifact; sessionID: string; actions: (item: Artifact) => MediaActions; onClosed: () => void;
}) {
  // Media that arrive meanwhile do not move the ones in view.
  const [pages] = useState(items);
  const [index, setIndex] = useState(() => Math.max(0, pages.findIndex(({ id }) => id === opened.id)));
  const [measured, setMeasured] = useState<{ id: string; width: number; height: number }>();
  const [broken, setBroken] = useState<string>();
  const strip = useRef<HTMLElement>(null);
  const leave = useRef<() => void>(undefined);
  const item = pages[index];
  const video = isVideo(item);
  const several = pages.length > 1;
  const url = api.artifactURL(sessionID, item.id);
  const still = (page?: Artifact) => page && (isVideo(page) && !page.hasThumbnail ? blank(page) : api.artifactURL(sessionID, page.id, true));
  const tile = document.querySelector<HTMLElement>(`[data-media="${CSS.escape(item.id)}"] button`);
  const [stage] = useState({ top: 76, bottom: 28, side: several ? 120 : 28 });
  const size = item.width && item.height ? { width: item.width, height: item.height } : measured?.id === item.id ? measured : undefined;
  const { copy, download, remove } = actions(item);

  useEffect(() => {
    const turn = (event: KeyboardEvent) => {
      const step = event.key === "ArrowRight" || event.key === "ArrowDown" ? 1 : event.key === "ArrowLeft" || event.key === "ArrowUp" ? -1 : 0;
      // The arrows of a menu or of the video's own controls stay theirs.
      if (!step || event.defaultPrevented || event.metaKey || event.altKey || (event.target as HTMLElement).closest?.("video, [role=menu], [role=alertdialog]")) return;
      if (!pages[index + step]) return;
      event.preventDefault();
      setIndex(index + step);
    };
    window.addEventListener("keydown", turn);
    return () => window.removeEventListener("keydown", turn);
  }, [index, pages]);

  useEffect(() => {
    strip.current?.querySelector("[aria-current]")?.scrollIntoView({ block: "nearest" });
  }, [index]);

  const chrome = (close: () => void) => {
    leave.current = close;
    return <>
      <div data-hero-chrome="" className="absolute end-6 top-5 z-10 flex items-center gap-2">
        <DropdownMenu.Root modal={false}>
          <DropdownMenu.Trigger asChild>
            <button type="button" aria-label={video ? "视频操作" : "图片操作"} title="更多操作" className={round}><DesktopIcon name="ellipsis" size={20} /></button>
          </DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content data-theme="dark" align="end" sideOffset={6} collisionPadding={8} aria-label={video ? "视频操作" : "图片操作"} className={cn(desktopMenuPanel, "min-w-[160px]")}>
              {canDownload() && <DropdownMenu.Item className={desktopMenuRow} onSelect={download}><Glyph name="download" size={18} />下载</DropdownMenu.Item>}
              {copy && <DropdownMenu.Item className={desktopMenuRow} onSelect={copy}><Glyph name="copy" size={18} />复制</DropdownMenu.Item>}
              <DropdownMenu.Separator className={desktopMenuRule} />
              <DropdownMenu.Item className={cn(desktopMenuRow, desktopMenuDanger)} onSelect={remove}><Glyph name="trash" size={18} />删除</DropdownMenu.Item>
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
        <button type="button" aria-label="关闭" title="关闭" className={round} onClick={close}><Glyph name="close" size={20} /></button>
      </div>
      {several && <nav ref={strip} data-hero-chrome="" aria-label="全部媒体" className="absolute end-0 top-[72px] bottom-4 overflow-y-auto overscroll-contain px-6 py-2 [scrollbar-width:none]">
        <ul className="flex flex-col gap-3">
          {pages.map((page, at) => <li key={page.id}>
            <button type="button" aria-label={`查看 ${page.name}`} title={page.name} aria-current={at === index || undefined} onClick={() => setIndex(at)}
              className="relative block size-15 overflow-hidden rounded-[12px] bg-white/10 opacity-60 outline-none hover:opacity-100 focus-visible:ring-2 focus-visible:ring-white aria-[current=true]:opacity-100 aria-[current=true]:ring-2 aria-[current=true]:ring-white motion-safe:transition-opacity [&_span>span]:scale-60">
              {isVideo(page) ? <VideoThumbnail thumbnailURL={page.hasThumbnail ? still(page) : undefined} />
                : <img src={still(page)} alt="" loading="lazy" draggable={false} className="size-full object-cover" />}
            </button>
          </li>)}
        </ul>
      </nav>}
    </>;
  };

  return <>
    <ImageHero src={video ? still(item)! : url} thumbnail={still(item)} label={item.name} source={tile} sourceCorner={15} stage={stage} size={size}
      media={video && broken !== item.id && <video key={item.id} data-hero-chrome="" src={url} controls autoPlay playsInline aria-label={item.name}
        className="absolute inset-0 size-full rounded-[inherit] bg-black object-contain"
        onLoadedMetadata={({ currentTarget }) => setMeasured({ id: item.id, width: currentTarget.videoWidth, height: currentTarget.videoHeight })}
        onError={() => setBroken(item.id)} />}
      overlay={broken === item.id && <p role="alert" className="absolute inset-x-4 top-1/2 -translate-y-1/2 text-center text-[15px] leading-5 text-white">无法播放这个视频，可以下载后查看。</p>}
      neighbours={{ previous: still(pages[index - 1]), next: still(pages[index + 1]) }}
      onPage={(step) => setIndex(index + step)}
      tap={(point) => { if (!point) leave.current?.(); }}
      chrome={chrome} onClosed={onClosed} />
    <span className="sr-only" aria-live="polite">{item.name}</span>
  </>;
}
