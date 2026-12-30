import { useState } from "react";
import { Glyph } from "./glyph";

type CatalogIconProps = { name: string; kind: "idea" | "feed"; desktop?: boolean; compact?: boolean };

export function CatalogIcon({ name, kind, desktop = false, compact = false }: CatalogIconProps) {
  const [failed, setFailed] = useState<string>();
  const layout = compact ? "grid size-9" : kind === "feed"
    ? desktop ? "absolute start-[14px] top-[19px] hidden size-9 md:grid" : "grid size-10"
    : desktop ? "grid size-11" : "grid size-[42px]";
  return <span aria-hidden="true" className={`${layout} shrink-0 place-items-center ${compact ? "" : "text-[#0264d4] dark:text-[#1493ff]"}`}>
    {name && name !== failed
      ? <img alt="" draggable={false} className="size-full object-contain" src={`/api/v1/icons/${encodeURIComponent(name)}`}
          onError={() => setFailed(name)} />
      : kind === "feed"
        ? <Glyph name="tab.feed" size={desktop ? 18 : 20} />
        : <Glyph name="tab.ideas" size={22} />}
  </span>;
}
