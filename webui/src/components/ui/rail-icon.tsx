import { Glyph } from "./glyph";
import type { GlyphName } from "./glyph";

const railGlyphs = { chat: "tab.chat", feed: "tab.feed", ideas: "tab.ideas", goals: "tab.goals", library: "tab.library", search: "search" } as const;

export type RailIconName = keyof typeof railGlyphs;

/**
 * A page icon of the desktop rail, the mobile tab bar and the sidebar tabs. It draws 26 px inside the 32 px rail box,
 * about the 22 px of ink the rail has always had.
 */
export function RailIcon({ name, size = 26, className }: { name: RailIconName; size?: number; className?: string }) {
  const glyph: GlyphName = railGlyphs[name];
  return <Glyph name={glyph} size={size} data-rail-icon={name} className={className} />;
}
