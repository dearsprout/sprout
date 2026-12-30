/**
 * The last background colour of each app, per appearance, kept in this browser. An app opens on this colour, so
 * its page does not flash in from the app's own background.
 */
const key = "sprout.app.backdrops.v1";
const limit = 60;
type Backdrops = Record<string, { light?: string; dark?: string }>;

function read(): Backdrops {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(key) ?? "{}");
    return value && typeof value === "object" && !Array.isArray(value) ? value as Backdrops : {};
  } catch { return {}; }
}

export function appBackdrop(appID: string, dark: boolean) {
  const color = read()[appID]?.[dark ? "dark" : "light"];
  return typeof color === "string" && /^rgb\([\d, ]+\)$/.test(color) ? color : undefined;
}

export function rememberAppBackdrop(appID: string, color: string) {
  const appearance = document.documentElement.dataset.theme === "dark" ? "dark" : "light";
  const { [appID]: known, ...rest } = read();
  if (known?.[appearance] === color) return;
  // The newest app goes last; the oldest ones make room.
  const entries = [...Object.entries(rest).slice(1 - limit), [appID, { ...known, [appearance]: color }]];
  try { localStorage.setItem(key, JSON.stringify(Object.fromEntries(entries))); } catch { /* The next opening starts on the app's background. */ }
}
