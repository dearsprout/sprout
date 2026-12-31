/**
 * The picture of a feed post, as iOS `SproutAPI.sameOriginAssetURL`: any http(s) address on this service's own
 * origin (an artifact, a published asset, an uploaded image), without credentials or a fragment and not the root.
 * Returns the path and query to load it with this page's sign-in; anything else shows no picture.
 */
export function feedImageSource(value: string | null | undefined, origin: string): string | undefined {
  if (!value || value.includes("\\") || /[\u0000-\u001f\u007f]/u.test(value)) return undefined;
  let base: URL;
  let url: URL;
  try {
    base = new URL(origin);
    url = new URL(value, base.origin + "/");
  } catch {
    return undefined;
  }
  if (base.protocol !== "http:" && base.protocol !== "https:") return undefined;
  if (url.origin !== base.origin || url.username || url.password || url.hash || !url.pathname || url.pathname === "/") return undefined;
  return url.pathname + url.search;
}

export function feedPictures(post: { imageUrls?: string[]; imageUrl?: string }, origin: string) {
  const urls = (post.imageUrls ?? [post.imageUrl]).map((value) => feedImageSource(value, origin));
  return [...new Set(urls.filter((url): url is string => Boolean(url)))].slice(0, 3);
}
