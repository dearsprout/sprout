import { useSyncExternalStore } from "react";

export type BrowserTheme = "system" | "light" | "dark";
export type PortraitSize = "small" | "medium" | "large" | "extraLarge";
/** Where the assistant's avatar is: over the page, as a round button at the bottom end, or nowhere. */
export type PortraitPlacement = "top" | "corner" | "hidden";
export type PortraitBackdrop = "system" | "light" | "dark";

export const appearanceStorageKey = "sprout.appearance";
export const portraitSizeStorageKey = "sprout.portraitSize";
export const portraitBackdropStorageKey = "sprout.portraitBackdrop";
export const portraitPlacementStorageKey = "sprout.portraitPlacement";

export const portraitSizeOverlap = 10;
export const portraitPlateHeight = 36;
export const headerControlSize = 44;

export interface PortraitMetrics { diameter: number; overlap: number; plateHeight: number; headerHeight: number }

export const portraitSizes: readonly (PortraitMetrics & { id: PortraitSize; title: string })[] = [
  // The same circle top for every size, a 35 pt plate that the
  // avatar covers by 4 pt, the name centred in the whole plate. Header height = diameter + plate - overlap + 4. As iOS.
  { id: "small", title: "小", diameter: 42.5, overlap: 4, plateHeight: 35, headerHeight: 77.5 },
  { id: "medium", title: "中", diameter: 54.5, overlap: 4, plateHeight: 35, headerHeight: 89.5 },
  { id: "large", title: "大", diameter: 67, overlap: 4, plateHeight: 35, headerHeight: 102 },
  { id: "extraLarge", title: "加大", diameter: 80.5, overlap: 4, plateHeight: 35, headerHeight: 115.5 },
] as const;

/** The header without an avatar: only its buttons. */
const plainHeader: PortraitMetrics = { diameter: 0, overlap: 0, plateHeight: headerControlSize, headerHeight: 56 };

export const portraitPlacements: readonly { id: PortraitPlacement; title: string }[] = [
  { id: "top", title: "顶部" },
  { id: "corner", title: "底部" },
  { id: "hidden", title: "隐藏" },
] as const;

export const portraitBackdrops: readonly { id: PortraitBackdrop; title: string }[] = [
  { id: "system", title: "系统" },
  { id: "light", title: "浅色" },
  { id: "dark", title: "深色" },
] as const;

export const browserModes: readonly { id: BrowserTheme; title: string }[] = [
  { id: "system", title: "系统" },
  { id: "light", title: "浅色" },
  { id: "dark", title: "深色" },
] as const;

export function parseBrowserTheme(value: string | null | undefined): BrowserTheme {
  if (value === "light") return "light";
  if (value === "dark") return "dark";
  return "system";
}

export function parsePortraitSize(value: string | null | undefined): PortraitSize {
  return portraitSizes.find((item) => item.id === value)?.id ?? "large";
}

export function parsePortraitBackdrop(value: string | null | undefined): PortraitBackdrop {
  return portraitBackdrops.find((item) => item.id === value)?.id ?? "system";
}

export function parsePortraitPlacement(value: string | null | undefined): PortraitPlacement {
  return portraitPlacements.find((item) => item.id === value)?.id ?? "corner";
}

export function portraitSizeMetrics(size: PortraitSize | "hidden"): PortraitMetrics {
  if (size === "hidden") return plainHeader;
  return portraitSizes.find((item) => item.id === size) ?? portraitSizes[2];
}

const hasDOM = typeof window !== "undefined" && typeof document !== "undefined";
const systemMedia = hasDOM ? window.matchMedia?.("(prefers-color-scheme: dark)") : undefined;
const listeners = new Set<() => void>();

function readStorage(key: string): string | null {
  if (!hasDOM) return null;
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeStorage(key: string, value: string) {
  if (!hasDOM) return;
  try {
    window.localStorage.setItem(key, value);
  } catch {
    /* Keep the preference in memory for this tab when storage is unavailable. */
  }
}

let theme: BrowserTheme = parseBrowserTheme(readStorage(appearanceStorageKey));
let portraitSize: PortraitSize = parsePortraitSize(readStorage(portraitSizeStorageKey));
let portraitBackdrop: PortraitBackdrop = parsePortraitBackdrop(readStorage(portraitBackdropStorageKey));
let portraitPlacement: PortraitPlacement = parsePortraitPlacement(readStorage(portraitPlacementStorageKey));

function prefersDark() {
  return theme === "dark" || (theme === "system" && Boolean(systemMedia?.matches));
}

function syncDOMTheme() {
  if (!hasDOM) return;
  document.documentElement.dataset.theme = prefersDark() ? "dark" : "light";
}

function notify() {
  syncDOMTheme();
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

if (hasDOM) {
  systemMedia?.addEventListener("change", notify);
  window.addEventListener("storage", (event) => {
    try {
      if (event.storageArea !== window.localStorage) return;
    } catch {
      return;
    }
    if (event.key === null || event.key === appearanceStorageKey) {
      theme = parseBrowserTheme(readStorage(appearanceStorageKey));
    }
    if (event.key === null || event.key === portraitSizeStorageKey) {
      portraitSize = parsePortraitSize(readStorage(portraitSizeStorageKey));
    }
    if (event.key === null || event.key === portraitBackdropStorageKey) {
      portraitBackdrop = parsePortraitBackdrop(readStorage(portraitBackdropStorageKey));
    }
    if (event.key === null || event.key === portraitPlacementStorageKey) {
      portraitPlacement = parsePortraitPlacement(readStorage(portraitPlacementStorageKey));
    }
    notify();
  });
  syncDOMTheme();
}

export function setBrowserTheme(next: BrowserTheme) {
  const normalized = parseBrowserTheme(next);
  writeStorage(appearanceStorageKey, normalized);
  if (theme === normalized) return;
  theme = normalized;
  notify();
}

export function setPortraitSize(next: PortraitSize) {
  const normalized = parsePortraitSize(next);
  writeStorage(portraitSizeStorageKey, normalized);
  if (portraitSize === normalized) return;
  portraitSize = normalized;
  notify();
}

export function setPortraitPlacement(next: PortraitPlacement) {
  const normalized = parsePortraitPlacement(next);
  writeStorage(portraitPlacementStorageKey, normalized);
  if (portraitPlacement === normalized) return;
  portraitPlacement = normalized;
  notify();
}

export function setPortraitBackdrop(next: PortraitBackdrop) {
  const normalized = parsePortraitBackdrop(next);
  writeStorage(portraitBackdropStorageKey, normalized);
  if (portraitBackdrop === normalized) return;
  portraitBackdrop = normalized;
  notify();
}

export function useBrowserTheme() {
  return useSyncExternalStore(subscribe, () => theme, () => "system" as BrowserTheme);
}

export function useBrowserDark() {
  return useSyncExternalStore(subscribe, prefersDark, () => false);
}

export function useSystemDark() {
  return useSyncExternalStore(subscribe, () => Boolean(systemMedia?.matches), () => false);
}

export function usePortraitSize() {
  return useSyncExternalStore(subscribe, () => portraitSize, () => "large" as PortraitSize);
}

export function usePortraitPlacement() {
  return useSyncExternalStore(subscribe, () => portraitPlacement, () => "corner" as PortraitPlacement);
}

/** The avatar's size in the page header, or hidden where it is not at the top. */
export function useHeaderPortraitSize(): PortraitSize | "hidden" {
  const size = usePortraitSize();
  return usePortraitPlacement() === "top" ? size : "hidden";
}

/** False when the user hides the assistant's avatar everywhere. */
export function useShowsAvatar() {
  return usePortraitPlacement() !== "hidden";
}

export function usePortraitBackdrop() {
  return useSyncExternalStore(subscribe, () => portraitBackdrop, () => "system" as PortraitBackdrop);
}
