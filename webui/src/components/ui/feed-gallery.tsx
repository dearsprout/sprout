import { useRef, useState } from "react";
import type { FeedPost } from "@/client/api";
import { ImageHero } from "@/components/ui/image-hero";
import { cn } from "@/lib/utils";
import { feedPictures } from "@/lib/feed-image";

export function FeedGallery({ post }: { post: FeedPost }) {
  const [failed, setFailed] = useState<string[]>([]);
  const [selected, select] = useState<string>();
  const grid = useRef<HTMLDivElement>(null);
  const urls = feedPictures(post, window.location.origin).filter(url => !failed.includes(url));
  if (!urls.length) return null;
  const index = selected ? urls.indexOf(selected) : -1;
  return <>
    <div ref={grid} className={cn("mt-3 grid w-full gap-1 overflow-hidden rounded-[14px]",
      urls.length === 1 ? "aspect-video" : urls.length === 2 ? "aspect-[2] grid-cols-2" : "aspect-video grid-cols-[2fr_1fr] grid-rows-2")}>
      {urls.map((url, i) => <button key={url} type="button" aria-label={urls.length === 1 ? "查看大图" : `查看第 ${i + 1} 张大图`}
        className={cn("min-h-0 min-w-0 overflow-hidden bg-muted", !i && urls.length === 3 && "row-span-2")}
        onClick={() => select(url)}>
        <img src={url} alt="" loading="lazy" onError={() => setFailed(old => [...old, url])}
          className="size-full object-cover motion-safe:transition-opacity hover:opacity-90" />
      </button>)}
    </div>
    {selected && index >= 0 && <ImageHero src={selected} thumbnail={selected} label={post.title}
      source={grid.current?.querySelectorAll("button")[index]} sourceCorner={14}
      neighbours={{ previous: urls[index - 1], next: urls[index + 1] }}
      onPage={step => select(urls[index + step])} onClosed={() => select(undefined)} />}
  </>;
}
