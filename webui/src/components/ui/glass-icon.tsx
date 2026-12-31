import type { CSSProperties } from "react";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import type { GlyphName } from "@/components/ui/glyph";
import type { LucideIcon } from "lucide-react";
import type { PhoneIcon } from "@/components/ui/phone-icon";
import { tapHaptic } from "@/lib/haptics";
import { cn } from "@/lib/utils";

/** A round glass control. iOS glyphs draw at 26 points; system symbols (Lucide) at 22. Presses give tap feedback. */
export function GlassIcon({ badge, label, icon: Icon, iconSize = 22, glyph, glyphSize = 26, action, className, expanded, title = label }: {
  badge?: boolean;
  label: string;
  glyphSize?: number;
  icon?: LucideIcon | typeof PhoneIcon;
  iconSize?: number;
  glyph?: GlyphName;
  action?: () => void;
  className?: string;
  expanded?: boolean;
  title?: string;
}) {
  return (
    <Button type="button" variant="glass" aria-label={label} title={title} aria-expanded={expanded} disabled={!action} onClick={action}
      onPointerDown={tapHaptic} className={cn("size-11 bg-card/60 p-0 text-foreground", badge && "relative", className)}>
      {badge && <span aria-hidden="true" className="pointer-events-none absolute end-1 top-1 size-2 rounded-full bg-blue-500 ring-2 ring-card" />}
      {glyph ? <Glyph name={glyph} size={glyphSize} /> : Icon && <Icon aria-hidden="true" className="size-(--icon-size)!" style={{ "--icon-size": `${iconSize}px` } as CSSProperties} strokeWidth={1.7} />}
    </Button>
  );
}
