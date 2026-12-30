import type { MouseEvent } from "react";
import { api } from "@/client/api";
import type { Artifact } from "@/client/api";
import { KeptPicture } from "@/components/ui/kept-picture";
import { cn } from "@/lib/utils";

/** Offered pictures in one bubble: a tap picks, the others fade, and from then on a tap enlarges. */
export function PictureChoices({ items, sessionID, radius, fill, picked, pick, open, keepComposerFocus }: {
  items: Artifact[]; sessionID: string; radius: string; fill?: string; picked?: string; pick?: (item: Artifact) => void; open: (id: string) => void;
  keepComposerFocus: (event: MouseEvent) => void;
}) {
  const picks = pick && !picked;
  return <ul aria-label="可选图片" style={{ backgroundColor: fill, borderRadius: radius }}
    className={cn("grid w-[375px] max-w-full min-w-0 gap-2 p-[11px]", items.length > 1 && "grid-cols-2")}>
    {items.map((item) => <li key={item.id} className="min-w-0">
      <button type="button" data-attachment={item.id} data-keep-composer-focused aria-pressed={picked === item.id}
        aria-label={`${picks ? "选择" : "查看"}第 ${item.choice!.number} 张${item.choice!.title ? `：${item.choice!.title}` : ""}`}
        onMouseDown={keepComposerFocus} onClick={() => picks ? pick(item) : open(item.id)}
        className={cn("relative block aspect-square w-full overflow-hidden rounded-[10px] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-sky-700 motion-safe:transition-opacity motion-safe:duration-200 dark:focus-visible:outline-sky-400",
          picked && picked !== item.id && "opacity-45")}>
        <KeptPicture src={api.artifactURL(sessionID, item.id, true)} className="size-full" />
        {picks && <span aria-hidden="true" className="absolute end-2.5 top-2.5 size-[22px] rounded-full border-2 border-white bg-black/8 shadow-[0_1px_4px_#00000040]" />}
      </button>
    </li>)}
  </ul>;
}
