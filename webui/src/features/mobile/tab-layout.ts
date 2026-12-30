// The mobile tab bar always has five slots, like the iOS `TabLayout`: a built-in page or an app the
// user dragged in from the sidebar. Displaced pages stay listed in the sidebar and can be put back.

export const builtInTabs = ["chat", "feed", "ideas", "goals", "library"] as const;
export type BuiltInTab = (typeof builtInTabs)[number];
export type TabSlot = `tab:${BuiltInTab}` | `app:${string}`;

export const standardLayout: readonly TabSlot[] = builtInTabs.map((tab) => `tab:${tab}` as const);
export const tabLayoutKey = "sprout.mobile.tabLayout.v1";

export function slotTab(slot: TabSlot): BuiltInTab | undefined {
  return slot.startsWith("tab:") ? slot.slice(4) as BuiltInTab : undefined;
}

export function slotApp(slot: TabSlot): string | undefined {
  return slot.startsWith("app:") ? slot.slice(4) : undefined;
}

export function isTabSlot(value: unknown): value is TabSlot {
  if (typeof value !== "string") return false;
  if (value.startsWith("tab:")) return (builtInTabs as readonly string[]).includes(value.slice(4));
  return value.startsWith("app:") && value.length > 4 && value.length <= 200 && !/[\u0000-\u001f\u007f]/u.test(value);
}

/** Reads a saved layout. Anything other than five distinct slots that keep the main chat is ignored. */
export function parseTabLayout(raw: string | null | undefined): TabSlot[] {
  if (!raw) return [...standardLayout];
  try {
    const value: unknown = JSON.parse(raw);
    if (Array.isArray(value) && value.length === 5 && value.every(isTabSlot)
        && new Set(value).size === 5 && value.includes("tab:chat")) return value as TabSlot[];
  } catch { /* Fall back to the standard bar. */ }
  return [...standardLayout];
}

/** The first four slots of the sidebar, in its order: the assistant's round button takes the end of the bar. */
export function cornerSlots(slots: readonly TabSlot[]): TabSlot[] {
  return slots.slice(0, 4);
}

/** Built-in pages that are not in the bar. */
export function displacedTabs(slots: readonly TabSlot[]): BuiltInTab[] {
  return builtInTabs.filter((tab) => !slots.includes(`tab:${tab}`));
}

/**
 * Puts `item` at `target`'s position by insertion: the rows in between shift by
 * one instead of trading places. An item from outside the bar is inserted there and pushes the last page that
 * may leave (never the main chat) out of the bar. Same rule as iOS `TabLayout.place`.
 */
export function placeTabSlot(slots: readonly TabSlot[], item: TabSlot, target: TabSlot): TabSlot[] {
  const to = slots.indexOf(target);
  if (item === target || to < 0) return [...slots];
  const next = [...slots];
  const from = next.indexOf(item);
  if (from >= 0) {
    next.splice(from, 1);
    next.splice(to, 0, item);
    return next;
  }
  next.splice(to, 0, item);
  for (let index = next.length - 1; index >= 0; index--) {
    if (next[index] !== "tab:chat" && next[index] !== item) { next.splice(index, 1); break; }
  }
  return next;
}

/** Puts `item` in `target`'s slot and moves `target` out of the bar. The main chat stays. */
export function replaceTabSlot(slots: readonly TabSlot[], target: TabSlot, item: TabSlot): TabSlot[] {
  const index = slots.indexOf(target);
  if (target === "tab:chat" || index < 0 || slots.includes(item)) return [...slots];
  const next = [...slots];
  next[index] = item;
  return next;
}

/** Apps that no longer exist give their slot back to the first displaced page. */
export function pruneTabLayout(slots: readonly TabSlot[], apps: ReadonlySet<string>): TabSlot[] {
  const next = [...slots];
  for (let index = 0; index < next.length; index++) {
    const app = slotApp(next[index]);
    if (app === undefined || apps.has(app)) continue;
    const page = displacedTabs(next)[0];
    if (page) next[index] = `tab:${page}`;
  }
  return next;
}

export function sameLayout(left: readonly TabSlot[], right: readonly TabSlot[]) {
  return left.length === right.length && left.every((slot, index) => slot === right[index]);
}

/**
 * How long the selection lens takes to reach another slot. About 150 ms between neighbours,
 * a little more for longer jumps.
 */
export function lensTravel(from: number, to: number) {
  const distance = Math.abs(to - from);
  return distance === 0 ? 0 : 150 + 35 * (distance - 1);
}
