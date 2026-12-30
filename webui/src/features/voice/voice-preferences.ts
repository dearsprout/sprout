import { useSyncExternalStore } from "react";

/**
 * 设置 → 声音, kept in this browser:
 * - 后台语音: a call keeps going while the page is in the background (another tab, minimised, locked). Off by
 *   default: phone browsers cut the microphone of a hidden page, so hiding it ends the call.
 */
const keys = { background: "sprout.voice.background" } as const;
const defaults = { background: false };
type Preference = keyof typeof keys;
const listeners = new Set<() => void>();

function read(preference: Preference) {
  if (typeof window === "undefined") return defaults[preference];
  try {
    const stored = window.localStorage.getItem(keys[preference]);
    return stored === null ? defaults[preference] : stored === "true";
  } catch {
    return defaults[preference];
  }
}

const values = { background: read("background") };

function notify() {
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

if (typeof window !== "undefined") {
  window.addEventListener("storage", (event) => {
    if (event.key !== null && !Object.values(keys).includes(event.key as never)) return;
    values.background = read("background");
    notify();
  });
}

function set(preference: Preference, value: boolean) {
  values[preference] = value;
  try {
    window.localStorage.setItem(keys[preference], String(value));
  } catch {
    /* Keep the choice for this tab when storage is unavailable. */
  }
  notify();
}

export function useBackgroundVoice() {
  return useSyncExternalStore(subscribe, () => values.background, () => defaults.background);
}

export function setBackgroundVoice(value: boolean) {
  set("background", value);
}
