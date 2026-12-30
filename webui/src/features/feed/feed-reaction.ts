import type { FeedReaction } from "@/client/api";

/**
 * Feed reactions keep their own meanings: `love` and `like` are positive, `dislike` is negative and null is no
 * reaction. Only the positive two draw the red heart. A tap sets `like` on an empty heart and clears any
 * reaction; the long-press (or right-click) menu picks one value or clears it.
 */
export type ReactionChoice = { value: FeedReaction; label: string };

export const reactionChoices: readonly ReactionChoice[] = [
  { value: "love", label: "很喜欢" },
  { value: "like", label: "喜欢" },
  { value: "dislike", label: "不喜欢" },
];

export function positiveReaction(reaction: FeedReaction | null | undefined) {
  return reaction === "like" || reaction === "love";
}

/** The value a plain tap asks for. */
export function tapReaction(current: FeedReaction | null | undefined): FeedReaction | null {
  return current ? null : "like";
}

/** A menu pick: choosing the current value again leaves it unchanged. */
export function pickReaction(current: FeedReaction | null | undefined, choice: FeedReaction | null) {
  return (current ?? null) === choice ? undefined : choice;
}

/** The button's accessible name: what the post holds now, or the action when empty. */
export function reactionLabel(reaction: FeedReaction | null | undefined) {
  switch (reaction) {
    case "love": return "已标记很喜欢，点按清除";
    case "like": return "已喜欢，点按清除";
    case "dislike": return "已标记不喜欢，点按清除";
    default: return "喜欢";
  }
}
