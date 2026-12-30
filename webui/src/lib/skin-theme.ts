import { useSyncExternalStore } from "react";
import type { Skin, SkinPaint } from "@/client/generated/api";

/** Where the colour of the user's bubbles comes from. */
export type BubbleSource = "skin" | "avatar" | "custom";

/** One drawing of a skin: the root's `viewBox` and what is inside it, painted in the text colour. */
export interface SkinDrawing { viewBox: string; body: string }

/** The files of one skin version, as this browser keeps them. */
export interface SkinFiles {
  fingerprint: string;
  icons: Record<string, SkinDrawing>;
  /** Bubble pictures by service path, as data URLs. */
  images: Record<string, string>;
}

/**
 * The skin on screen. Kept outside React because glyphs are drawn everywhere, and outside the features because they
 * are drawn by the lowest components. It changes only once every file of a skin is here (`features/identity/skins.ts`).
 */
export interface SkinTheme {
  id?: string;
  bubble?: Skin["bubble"];
  bubbleSource?: BubbleSource;
  icons: SkinFiles["icons"];
  images: SkinFiles["images"];
  terms?: Skin["terms"];
}

const plain: SkinTheme = { icons: {}, images: {} };
let theme = plain;
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export function applySkin(skin?: Skin, files?: SkinFiles, bubbleSource?: BubbleSource) {
  theme = skin && files
    ? { id: skin.id, bubble: skin.bubble, bubbleSource, icons: files.icons, images: files.images, terms: skin.terms }
    : plain;
  for (const listener of listeners) listener();
}

/**
 * The names of the app's parts, which a skin can replace: 应用 becomes 小册 in 纸间. Every visible text takes them from
 * here when it is drawn; the app draws itself again when the skin changes, so keep them out of module constants.
 */
export const term = {
  get app() { return theme.terms?.app ?? "应用"; },
  get idea() { return theme.terms?.idea ?? "灵感"; },
  get goal() { return theme.terms?.goal ?? "目标"; },
  get tracking() { return theme.terms?.tracking ?? "事项"; },
  get library() { return theme.terms?.library ?? "资源"; },
  get feed() { return theme.terms?.feed ?? "动态"; },
};

export function useSkinTheme() {
  return useSyncExternalStore(subscribe, () => theme, () => plain);
}

/** The skin's drawing of a glyph, or undefined where it has none. `chat.small` is the web's own small chat bubble. */
export function useSkinDrawing(glyph: string | undefined): SkinDrawing | undefined {
  const key = glyph === "chat.small" ? "tab.chat" : glyph;
  return useSyncExternalStore(subscribe, () => key === undefined ? undefined : theme.icons[key], () => undefined);
}

/** Paints a user bubble: the skin's gradient or picture over its plain colour. `radius` rounds a stretched picture. */
export function paintStyle(paint: SkinPaint, images: Record<string, string> = {}, radius?: string) {
  const { gradient, image, insets } = paint;
  const layers: string[] = [];
  const url = image && `url("${images[image] ?? image}")`;
  const tiles = paint.mode === "tile";
  const sliced = Boolean(url && !tiles && insets?.some((edge) => edge > 0));
  if (url && !sliced) layers.push(url);
  if (gradient?.stops?.length) {
    layers.push(`linear-gradient(${gradient.angle}deg, ${gradient.stops.map(({ color, at }) => `${color} ${at * 100}%`).join(", ")})`);
  }
  return {
    backgroundColor: paint.fill,
    color: paint.text,
    ...(layers.length > 0 && { backgroundImage: layers.join(", ") }),
    ...(url && !sliced && !tiles && { backgroundSize: layers.length > 1 ? "100% 100%, auto" : "100% 100%" }),
    // The corners of a stretched picture keep their size; it covers the whole bubble, corners included.
    ...(sliced && {
      borderStyle: "solid", borderWidth: 0,
      borderImage: `${url} ${insets!.join(" ")} fill / ${insets!.map((edge) => `${edge}px`).join(" ")} stretch`,
      ...(radius && { clipPath: `inset(0 round ${radius})` }),
    }),
  };
}
