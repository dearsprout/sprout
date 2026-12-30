import { useEffect, useRef, useState } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import type { FeedPage, FeedPost } from "@/client/api";
import { errorMessage } from "@/client/format";
import { FormSheet } from "@/components/ui/form-sheet";
import { Glyph } from "@/components/ui/glyph";
import { MessageMarkdown } from "@/features/chat/message-markdown";
import { Input } from "@/components/ui/input";
import { term } from "@/lib/skin-theme";

type Search = (query: string, cursor?: string, signal?: AbortSignal) => Promise<FeedPage>;

/**
 * Searches saved posts by title and body (`GET /feed/search?q=`). Results follow the typing after a short pause;
 * clearing the field drops them, and closing returns to the Feed as it was.
 */
export function FeedSearchDialog({ search, close, age }: { search: Search; close: () => void; age: (value: string) => string }) {
  const [query, setQuery] = useState("");
  const [result, setResult] = useState<{ query: string; posts: FeedPost[]; next?: string }>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const request = useRef<AbortController>(null);
  const field = useRef<HTMLInputElement>(null);
  const text = query.trim();

  async function run(value: string, cursor?: string) {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setLoading(true);
    setError("");
    try {
      const page = await search(value, cursor, controller.signal);
      if (controller.signal.aborted) return;
      setResult((old) => ({ query: value, posts: cursor && old ? [...old.posts, ...page.posts.filter((post) => !old.posts.some((item) => item.id === post.id))] : page.posts, next: page.nextCursor }));
    } catch (failure) {
      if (!controller.signal.aborted) setError(errorMessage(failure));
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }

  useEffect(() => {
    if (!text) {
      request.current?.abort();
      setResult(undefined);
      setLoading(false);
      setError("");
      return;
    }
    const timer = window.setTimeout(() => void run(text), 300);
    return () => window.clearTimeout(timer);
  }, [text]);
  useEffect(() => () => request.current?.abort(), []);

  return <FormSheet title={`搜索${term.feed}`} description={`按标题和正文查找已保存的${term.feed}。`} close={close} rest={1} wide="max-h-[85dvh] overflow-y-auto" data-testid="feed-search-dialog">
    <form role="search" className="relative" onSubmit={(event) => { event.preventDefault(); if (text) void run(text); }}>
      <Input ref={field} value={query} autoFocus enterKeyHint="search" maxLength={200} aria-label={`搜索${term.feed}`}
        placeholder="搜索标题或正文" data-testid="feed-search-input" className="pe-10" onChange={(event) => setQuery(event.target.value)} />
      {query && <button type="button" aria-label="清除搜索" data-testid="feed-search-clear"
        className="absolute inset-y-0 end-0 grid w-10 place-items-center text-[#676c6c] dark:text-[#adadad]"
        onClick={() => { setQuery(""); field.current?.focus({ preventScroll: true }); }}>
        <Glyph name="close" size={18} />
      </button>}
    </form>
    {error && <Failure message={error} />}
    {result && result.query === text && <div className="flex flex-col" data-testid="feed-search-results">
      {result.posts.length === 0 && <p role="status" className="text-[15px] text-[#676c6c] dark:text-[#adadad]">没有找到相关{term.feed}。</p>}
      {result.posts.map((post, index) => <article key={post.id} className="flex flex-col gap-1 py-3">
        {index > 0 && <div aria-hidden="true" className="-mt-3 mb-2 h-px bg-[#e6e6e6] dark:bg-[#2a2a2a]" />}
        <h3 data-selectable="" className="text-[17px] leading-[22px] font-semibold wrap-anywhere">{post.title}</h3>
        <MessageMarkdown data-selectable="" text={post.body} className="text-[16px] leading-[21px]" />
        <span className="text-[15px] tabular-nums text-[#676c6c] dark:text-[#adadad]">{age(post.publishedAt)}</span>
      </article>)}
      {result.next && <button type="button" disabled={loading} onClick={() => void run(result.query, result.next)}
        className="self-start text-[17px] text-[#0264d4] disabled:text-[#676c6c] dark:text-[#1493ff]">{loading ? "正在加载" : "更多结果"}</button>}
    </div>}
    {loading && !result?.next && <Loading page />}
  </FormSheet>;
}
