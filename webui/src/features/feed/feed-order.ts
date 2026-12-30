type Page<P> = { posts: P[]; nextCursor?: string };

/**
 * After another device reorders the Feed, rebuilds the saved list from the fresh head: reads pages from its
 * cursor until the list is as deep as before. Any page error falls back to the head alone with its cursor, a
 * valid first page. Duplicates keep their first place.
 */
export async function rebuildOrder<P extends { id: string }>(head: Page<P>, depth: number, page: (cursor: string) => Promise<Page<P>>) {
  const known = new Set<string>();
  const dedupe = (list: P[], into: P[]) => { for (const post of list) if (!known.has(post.id)) { known.add(post.id); into.push(post); } return into; };
  const posts = dedupe(head.posts, []);
  const headSize = posts.length;
  let cursor = head.nextCursor;
  try {
    while (cursor && posts.length < depth) {
      const next = await page(cursor);
      dedupe(next.posts, posts);
      if (next.nextCursor === cursor) break;
      cursor = next.nextCursor;
    }
  } catch {
    return { posts: posts.slice(0, headSize), nextCursor: head.nextCursor, reset: true };
  }
  return { posts, nextCursor: cursor, reset: false };
}

/**
 * Puts the rebuilt saved order on screen. A post changed here since the head was read keeps its local copy;
 * deleted posts stay out; temporary Wire cards stay after the saved posts.
 */
export function placeRebuilt<P extends { id: string; temporary?: boolean }>(old: P[], saved: P[], deleted: ReadonlySet<string>, keepLocal: (post: P) => boolean) {
  const local = new Map(old.map((post) => [post.id, post]));
  const ordered = saved.filter((post) => !deleted.has(post.id)).map((post) => {
    const cached = local.get(post.id);
    return cached && !cached.temporary && keepLocal(cached) ? cached : post;
  });
  const ids = new Set(ordered.map((post) => post.id));
  return [...ordered, ...old.filter((post) => post.temporary && !ids.has(post.id) && !deleted.has(post.id))];
}
