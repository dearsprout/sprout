import type { SVGProps } from "react";
import { CircleCheck } from "lucide-react";
import { cn } from "@/lib/utils";
import { Glyph } from "./glyph";
import type { GlyphName } from "./glyph";

/** Desktop icons by role, each one of the app's own drawings. */
const desktopIcons = {
  chat: "tab.chat",
  search: "search",
  feed: "tab.feed",
  ideas: "tab.ideas",
  library: "tab.library",
  appNew: "app.new",
  download: "download",
  menu: "menu",
  plus: "plus",
  microphone: "mic",
  listBullet: "tasks",
  shieldCheck: "approval",
  fingerprint: "identity",
  monitor: "browser",
  pencil: "edit",
  assistant: "assistant",
  arrowShare: "share",
  arrowUp: "send",
  globe: "browser",
  ellipsis: "more",
  sliders: "sliders",
  x: "close",
  folder: "folder",
  document: "document",
  chevronUpDown: "chevron.updown",
  chevronDown: "chevron.down",
  lines: "menu",
  sort: "filter",
} as const satisfies Record<string, GlyphName>;

export type DesktopIconName = keyof typeof desktopIcons | "circleCheckFilled";

/** Desktop icon by role, `size` px across. `circleCheckFilled` is a filled circle with the check in the page colour. */
export function DesktopIcon({ name, size = 24, className, style, ...props }: {
  name: DesktopIconName;
  size?: number;
} & Omit<SVGProps<SVGSVGElement>, "name" | "ref">) {
  if (name !== "circleCheckFilled") return <Glyph name={desktopIcons[name]} size={size} data-icon={name} className={className} style={style} {...props} />;
  return <CircleCheck aria-hidden="true" data-icon={name} size={size} strokeWidth={1.75}
    className={cn("shrink-0 [&>circle]:fill-current [&>path]:stroke-white dark:[&>path]:stroke-[#171717]", className)}
    style={{ width: size, height: size, ...style }} {...props} />;
}
