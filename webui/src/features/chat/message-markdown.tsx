import { lazy, Suspense, useState } from "react";
import remarkGfm from "remark-gfm";
import { safeLink } from "@/components/ui/inline-markdown";
import { cn } from "@/lib/utils";
import { prepareChatMarkdownMapped } from "./stream-reveal";
import type { FreshSegment } from "./stream-reveal";

// Start fetching the renderer with the chat, so a reply rarely shows its raw syntax first. A lazy component shows its
// fallback once even when its code is here, so a loaded renderer is used directly.
let loaded: typeof import("react-markdown").default | undefined;
/** Settles when replies can render as Markdown. */
export const markdownReady = import("react-markdown").then((module) => { loaded = module.default; return module; });
markdownReady.catch(() => undefined);
const LazyMarkdown = lazy(() => markdownReady);

const joiner = "​";

/** Chat Markdown as the renderer reads it (see `prepareChatMarkdownMapped`). */
export function prepareChatMarkdown(text: string) {
  return prepareChatMarkdownMapped(text).text;
}

type MarkdownNode = { value?: unknown; children?: MarkdownNode[] };

type HastNode = {
  type: string; value?: string; tagName?: string; properties?: Record<string, unknown>; children?: HastNode[];
  position?: { start: { offset?: number } };
};

/**
 * Wraps the text of a streaming reply that is still fading in (offsets in the prepared source) in spans whose
 * animation started `delay` ago, so a re-render or a remount continues each fade instead of restarting it.
 */
function fadeFresh(segments: readonly FreshSegment[]) {
  const wrap = (node: HastNode) => {
    if (!node.children) return;
    node.children = node.children.flatMap((child) => {
      wrap(child);
      const start = child.position?.start.offset;
      if (child.type !== "text" || !child.value || start === undefined) return [child];
      const value = child.value;
      const end = start + value.length;
      const hits = segments.filter((segment) => segment.to > start && segment.from < end);
      if (!hits.length) return [child];
      const pieces: HastNode[] = [];
      let cursor = 0;
      for (const segment of hits) {
        const from = Math.max(cursor, segment.from - start);
        const to = Math.min(value.length, segment.to - start);
        if (to <= from) continue;
        if (from > cursor) pieces.push({ type: "text", value: value.slice(cursor, from) });
        pieces.push({ type: "element", tagName: "span", properties: {
          className: ["sprout-stream-fresh"], style: `animation-delay:${Math.round(segment.delay)}ms`,
        }, children: [{ type: "text", value: value.slice(from, to) }] });
        cursor = to;
      }
      if (cursor < value.length) pieces.push({ type: "text", value: value.slice(cursor) });
      return pieces;
    });
  };
  return () => (tree: HastNode) => wrap(tree);
}

/** Drops the zero-width helpers again after parsing, so copied text matches what the author wrote. */
function stripJoiners() {
  const strip = (node: MarkdownNode) => {
    if (typeof node.value === "string") node.value = node.value.replaceAll(joiner, "");
    node.children?.forEach(strip);
  };
  return (tree: MarkdownNode) => strip(tree);
}
// GitHub-flavoured Markdown adds tables, strikethrough, task lists and bare links.
const remarkPlugins = [remarkGfm, stripJoiners];

const components = {
  a: ({ href, children }: { href?: string; children?: React.ReactNode }) => {
    const url = href ? safeLink(href) : undefined;
    if (!url) return <span>{children}</span>;
    const web = url.protocol !== "mailto:";
    return <a href={url.href} className="text-[#0264d4] underline-offset-2 hover:underline dark:text-[#1493ff]"
      {...(web ? { target: "_blank", rel: "noreferrer noopener" } : {})}>{children}</a>;
  },
  // Wide tables scroll sideways inside the bubble instead of widening it.
  table: ({ children }: { children?: React.ReactNode }) => (
    <div className="max-w-full overflow-x-auto rounded-[10px] border border-black/10 dark:border-white/14">
      <table className="w-max min-w-full border-collapse text-[0.94em]">{children}</table>
    </div>
  ),
  // Table cells ignore max-width; a capped box inside lets long cells wrap while short ones keep their width.
  th: ({ children, style }: { children?: React.ReactNode; style?: React.CSSProperties }) =>
    <th style={style}><div className="max-w-[220px]">{children}</div></th>,
  td: ({ children, style }: { children?: React.ReactNode; style?: React.CSSProperties }) =>
    <td style={style}><div className="max-w-[220px]">{children}</div></td>,
  // Remote images are not fetched from a chat reply; their description stays readable.
  img: ({ alt }: { alt?: string }) => alt ? <span>{alt}</span> : null,
};

/** An assistant reply rendered as block Markdown: headings, lists, quotes, code and rules. */
export function MessageMarkdown({ text, className, testID, fresh, ...rest }: {
  text: string; className?: string; testID?: string; "data-message-body"?: string;
  /** A streaming reply's stretches still fading in, as character ranges of `text`. */
  fresh?: readonly FreshSegment[];
}) {
  const [Markdown] = useState(() => loaded ?? LazyMarkdown);
  const prepared = prepareChatMarkdownMapped(text);
  const rehypePlugins = fresh?.length
    ? [fadeFresh(fresh.map((segment) => ({ ...segment, from: prepared.offset(segment.from), to: prepared.offset(segment.to) })))]
    : undefined;
  return <div {...rest} data-testid={testID} className={cn(
    "chat-markdown min-w-0 whitespace-normal wrap-anywhere",
    "[&>*+*]:mt-2.5 [&_h1]:text-[1.15em] [&_h1]:font-semibold [&_h2]:text-[1.1em] [&_h2]:font-semibold [&_h3]:font-semibold [&_h4]:font-semibold [&_h5]:font-semibold [&_h6]:font-semibold",
    "[&_ul]:list-disc [&_ol]:list-decimal [&_ul]:ps-5 [&_ol]:ps-6 [&_li+li]:mt-1 [&_li>ul]:mt-1 [&_li>ol]:mt-1",
    "[&_blockquote]:border-s-[3px] [&_blockquote]:border-black/15 [&_blockquote]:ps-3 [&_blockquote]:text-[#00040996] dark:[&_blockquote]:border-white/20 dark:[&_blockquote]:text-[#adadad]",
    "[&_code]:rounded [&_code]:bg-black/6 [&_code]:px-1 [&_code]:font-mono [&_code]:text-[0.92em] dark:[&_code]:bg-white/10",
    "[&_pre]:overflow-x-auto [&_pre]:rounded-xl [&_pre]:bg-black/6 [&_pre]:p-3 [&_pre]:whitespace-pre dark:[&_pre]:bg-white/8 [&_pre_code]:bg-transparent [&_pre_code]:p-0",
    "[&_hr]:border-black/12 dark:[&_hr]:border-white/16 [&_strong]:font-semibold",
    "[&_th]:bg-black/4 [&_th]:px-2.5 [&_th]:py-1.5 [&_th]:text-start [&_th]:font-semibold dark:[&_th]:bg-white/6",
    "[&_td]:px-2.5 [&_td]:py-1.5 [&_td]:align-top [&_th]:min-w-[44px]",
    "[&_tr+tr]:border-t [&_tr+tr]:border-black/10 dark:[&_tr+tr]:border-white/14 [&_thead+tbody_tr:first-child]:border-t [&_thead+tbody_tr:first-child]:border-black/10",
    "[&_td+td]:border-s [&_th+th]:border-s [&_td+td]:border-black/10 [&_th+th]:border-black/10 dark:[&_td+td]:border-white/14 dark:[&_th+th]:border-white/14",
    "[&_input[type=checkbox]]:me-1.5 [&_li:has(>input)]:list-none",
    className,
  )}>
    <Suspense fallback={<span className="whitespace-pre-wrap">{text}</span>}>
      <Markdown components={components} remarkPlugins={remarkPlugins} rehypePlugins={rehypePlugins}>{prepared.text}</Markdown>
    </Suspense>
  </div>;
}
