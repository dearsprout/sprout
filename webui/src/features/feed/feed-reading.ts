import type { FeedPost } from "../../client/api";

/**
 * A refresh puts the service's newest page on top, new publications included, and keeps the older rows already read
 * below it. As iOS `replaceHead`: no "new posts" banner, nothing to tap.
 */
export function refreshFeedReading(current: FeedPost[], incoming: FeedPost[], deleted: ReadonlySet<string>) {
  const seen = new Set<string>();
  return [...incoming, ...current].filter((post) => {
    if (deleted.has(post.id) || seen.has(post.id)) return false;
    seen.add(post.id);
    return true;
  });
}

/** A post published while the page is open takes its place by publication time, newest first (iOS `apply`). */
export function insertFeedPost(current: FeedPost[], post: FeedPost) {
  if (current.some((item) => item.id === post.id)) return current.map((item) => item.id === post.id ? post : item);
  const index = current.findIndex((item) => item.publishedAt < post.publishedAt
    || (item.publishedAt === post.publishedAt && item.id < post.id));
  return index < 0 ? [...current, post] : [...current.slice(0, index), post, ...current.slice(index)];
}
