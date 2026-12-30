import { useLayoutEffect, useRef } from "react";
import { cn } from "@/lib/utils";

/** Enough for a 218 pt square on a 3x screen; a camera original is about twenty times as large. */
const side = 654;
const drawn = new Map<string, HTMLCanvasElement>();
const loading = new Map<string, Promise<HTMLCanvasElement>>();

function draw(src: string) {
  let work = loading.get(src);
  if (!work) {
    work = (async () => {
      const image = new Image();
      image.src = src;
      await image.decode();
      const { naturalWidth: width, naturalHeight: height } = image;
      const scale = Math.min(1, side / Math.min(width, height));
      const canvas = document.createElement("canvas");
      canvas.width = Math.max(1, Math.round(width * scale));
      canvas.height = Math.max(1, Math.round(height * scale));
      const paint = canvas.getContext("2d");
      if (!paint) throw new Error("canvas unavailable");
      paint.imageSmoothingQuality = "high";
      paint.drawImage(image, 0, 0, canvas.width, canvas.height);
      drawn.set(src, canvas);
      for (const oldest of drawn.keys()) {
        if (drawn.size <= 40) break;
        drawn.delete(oldest);
      }
      return canvas;
    })();
    loading.set(src, work);
    void work.catch(() => undefined).then(() => { loading.delete(src); });
  }
  return work;
}

/** Settles when every picture now being fetched is on screen or has failed. */
export function picturesSettled() {
  return Promise.allSettled(loading.values());
}

function copy(canvas: HTMLCanvasElement) {
  const next = document.createElement("canvas");
  next.width = canvas.width;
  next.height = canvas.height;
  next.getContext("2d")?.drawImage(canvas, 0, 0);
  return next;
}

/**
 * A picture in the message list. The list removes rows that scroll away and builds them again, and an `<img>` would be
 * empty until the original is checked with the service and decoded once more, which shows as a flash. This one is
 * decoded and scaled down once; after that it is on screen in the same frame as its row. A new `src` replaces the old
 * picture only when it is ready.
 */
export function KeptPicture({ src, className, onError }: { src: string; className?: string; onError?: () => void }) {
  const host = useRef<HTMLSpanElement>(null);
  const failed = useRef(onError);
  failed.current = onError;
  useLayoutEffect(() => {
    let live = true;
    const show = (canvas: HTMLCanvasElement) => {
      // One canvas has one place in the page; the same picture elsewhere gets a copy.
      const own = canvas.isConnected && canvas.parentNode !== host.current ? copy(canvas) : canvas;
      own.className = "block size-full";
      own.style.objectFit = "inherit";
      host.current?.replaceChildren(own);
    };
    const ready = drawn.get(src);
    if (ready) {
      drawn.delete(src);
      drawn.set(src, ready);
      show(ready);
    } else void draw(src).then((canvas) => { if (live) show(canvas); }, () => { if (live) failed.current?.(); });
    return () => { live = false; };
  }, [src]);
  return <span ref={host} aria-hidden="true" className={cn("block overflow-hidden object-cover", className)} />;
}
