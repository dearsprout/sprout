import { FeedGallery } from "@/components/ui/feed-gallery";
import { useEffect, useState } from "react";
import { APIError, api } from "@/client/api";
import type { FeedPost } from "@/client/api";
import { errorMessage, formatDate } from "@/client/format";
import { CatalogIcon } from "@/components/ui/catalog-icon";
import { DetentSheet } from "@/components/ui/detent-sheet";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { Failure, Loading } from "@/components/ui/feedback";
import { isPhone } from "@/lib/phone";
import { term } from "@/lib/skin-theme";
import { MessageMarkdown } from "./message-markdown";

function webAddress(value?: string) {
  try {
    const url = new URL(value ?? "");
    return url.protocol === "https:" || url.protocol === "http:" ? url : undefined;
  } catch { return undefined; }
}

/** A post quoted in the chat, over it. */
export function FeedPostReference({ id, title, close }: { id: string; title: string; close: () => void }) {
  const [phone] = useState(isPhone);
  const [post, setPost] = useState<FeedPost>();
  const [error, setError] = useState("");
  const [gone, setGone] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    void api.feedPost(id, controller.signal).then((found) => {
      if (!controller.signal.aborted) setPost(found);
    }).catch((failure: unknown) => {
      if (controller.signal.aborted) return;
      const missing = failure instanceof APIError && failure.status === 404;
      setGone(missing);
      setError(missing ? `这条${term.feed}已删除。` : errorMessage(failure));
    });
    return () => controller.abort();
  }, [id, attempt]);

  const source = webAddress(post?.sourceUrl);
  const heading = post?.title ?? title;
  const body = <div className="px-5 pt-14 pb-[max(20px,env(safe-area-inset-bottom))]">
    {post ? <article className="flex min-w-0 items-start gap-3.5 motion-safe:animate-[sprout-fade-in_200ms_ease-out]">
      <CatalogIcon name={post.icon} kind="feed" />
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <h2 className="text-lg font-semibold wrap-anywhere">{post.title}</h2>
        <MessageMarkdown data-selectable="" text={post.body} className="text-base leading-[21px]" />
        {source && <a href={source.href} target="_blank" rel="noreferrer noopener" className="self-start text-base text-link">{source.hostname}</a>}
        <FeedGallery post={post} />
        <p className="pt-2 text-sm text-muted-foreground">{formatDate(post.publishedAt)}</p>
      </div>
    </article> : error ? <div className="flex flex-col items-start gap-3">
      <Failure message={error} />
      {!gone && <button type="button" className="text-lg text-link" onClick={() => { setError(""); setAttempt((count) => count + 1); }}>重试</button>}
    </div> : <Loading page label={`正在读取${term.feed}`} />}
  </div>;
  if (phone) return <DetentSheet title={heading} description={`${term.feed}详情`} close={close} closeLabel="关闭" rest={0.62}>{body}</DetentSheet>;
  return <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
    <DialogContent className="max-h-[85dvh] max-w-[560px] overflow-y-auto p-0">
      <DialogTitle className="sr-only">{heading}</DialogTitle>
      <DialogDescription className="sr-only">{term.feed}详情</DialogDescription>
      {body}
    </DialogContent>
  </Dialog>;
}
