import { Film, Play } from "@/components/ui/icons";
import { useState } from "react";

export function VideoThumbnail({ thumbnailURL }: { thumbnailURL?: string }) {
  const [failed, setFailed] = useState(false);
  const hasCover = thumbnailURL && !failed;
  return <span aria-hidden="true" className="relative grid size-full place-items-center overflow-hidden bg-stone-100 text-stone-500 dark:bg-[#2c2c2e] dark:text-[#adadad]">
    {hasCover ? <>
      <img src={thumbnailURL} alt="" draggable={false} loading="lazy" className="size-full object-cover" onError={() => setFailed(true)} />
      <span className="absolute inset-0 grid place-items-center"><span className="grid size-10 place-items-center rounded-full bg-black/55 text-white">
        <Play aria-hidden="true" className="size-4" fill="currentColor" />
      </span></span>
    </> : <Film data-slot="video-placeholder" aria-hidden="true" className="size-7" strokeWidth={1.55} />}
  </span>;
}
