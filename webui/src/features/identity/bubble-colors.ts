import { useMemo } from "react";
import type { Avatar } from "@/client/api";
import { useBrowserDark } from "@/lib/browser-theme";
import { paintStyle, useSkinTheme } from "@/lib/skin-theme";
import type { SkinTheme } from "@/lib/skin-theme";
import { resolveChatBubbleColors } from "./portrait";
import type { ResolvedBubbleColors } from "./portrait";

/** The user's own colour counts only while it is the chosen source; the service keeps it for later. */
const customColor = (theme: SkinTheme, avatar: Avatar) =>
  theme.bubbleSource === undefined || theme.bubbleSource === "custom" ? avatar.chatThemeColorOverride : undefined;

/** Colours of the user's bubbles, from the skin, the avatar or the user's own pick (iOS `SproutStore.bubbleColors`). */
export function useBubbleColors(avatar: Avatar): ResolvedBubbleColors {
  const theme = useSkinTheme();
  const dark = useBrowserDark();
  return useMemo(() => {
    const paint = theme.bubbleSource === "skin" ? theme.bubble?.[dark ? "dark" : "light"] : undefined;
    if (!paint) return resolveChatBubbleColors(customColor(theme, avatar), avatar.chatThemeColor, dark);
    return { background: paint.fill, foreground: paint.text, surface: (radius) => paintStyle(paint, theme.images, radius) };
  }, [theme, dark, avatar.chatThemeColorOverride, avatar.chatThemeColor]);
}

/** A bubble filled with these colours. */
export function bubbleSurface(colors: ResolvedBubbleColors, radius?: string) {
  return colors.surface?.(radius) ?? { backgroundColor: colors.background, color: colors.foreground };
}

/** The chat's colour for apps, "" when there is none. */
export function useChatAccent(avatar: Avatar) {
  const theme = useSkinTheme();
  const picked = theme.bubbleSource === "skin" ? theme.bubble?.light.fill : customColor(theme, avatar);
  return [picked, avatar.chatThemeColor].find((color) => color && /^#[0-9a-f]{6}$/i.test(color)) ?? "";
}
