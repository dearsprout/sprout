import type { SVGProps } from "react";
import { useSkinDrawing } from "../../lib/skin-theme.ts";
import type { SkinDrawing } from "../../lib/skin-theme.ts";
import { cn } from "../../lib/utils.ts";
import { glyphPaths, type GlyphName } from "./glyph-paths";

export type { GlyphName };

/** Matches iOS `Glyph` + `glyphSize(canvas, weight:)`: the 26-unit drawing canvas spans `size` px. A skin can redraw it. */
export function Glyph(props: GlyphProps) {
  const skinned = useSkinDrawing(props.name);
  if (!skinned) return <PlainGlyph {...props} />;
  const { name, size = 26, weight: _, ...rest } = props;
  return <SkinIcon drawing={skinned} size={size} data-glyph={name} {...rest} />;
}

type GlyphProps = { name: GlyphName; size?: number; weight?: "light" | "regular" | "semibold" } & Omit<SVGProps<SVGSVGElement>, "name">;

function PlainGlyph({ name, size = 26, weight = "regular", className, style, ...props }: GlyphProps) {
  const glyph: { w: number; d: string; f: string; nonzero?: boolean } = glyphPaths[name];
  const width = glyph.w * { light: 0.78, regular: 1, semibold: 1.25 }[weight];
  return (
    <svg
      viewBox="0 0 26 26"
      aria-hidden="true"
      data-glyph={name}
      className={cn("shrink-0", className)}
      style={{ width: size, height: size, ...style }}
      {...props}
    >
      {glyph.d && <path d={glyph.d} fill="none" stroke="currentColor" strokeWidth={width} strokeLinecap="round" strokeLinejoin="round" />}
      {glyph.f && <path d={glyph.f} fill="currentColor" fillRule={glyph.nonzero ? "nonzero" : "evenodd"} />}
    </svg>
  );
}

/** A glyph as another skin draws it (`src`), or as it is without a skin. */
export function GlyphPreview({ name, src, size }: { name: GlyphName; src?: string; size: number }) {
  if (!src) return <PlainGlyph name={name} size={size} />;
  const mask = `url("${src}") center / contain no-repeat`;
  return <span aria-hidden="true" className="block shrink-0 bg-current" style={{ width: size, height: size, mask, WebkitMask: mask }} />;
}

/** A skin's drawing, its square canvas spanning `size` px, in the text colour. */
export function SkinIcon({ drawing, size, className, style, ...props }: { drawing: SkinDrawing; size: number } & Omit<SVGProps<SVGSVGElement>, "name">) {
  return <svg viewBox={drawing.viewBox} aria-hidden="true" className={cn("shrink-0", className)} style={{ width: size, height: size, ...style }}
    {...props} dangerouslySetInnerHTML={{ __html: drawing.body }} />;
}
