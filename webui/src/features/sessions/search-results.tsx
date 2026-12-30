import { LoaderCircle } from "lucide-react";
import { Search } from "@/components/ui/icons";
import type { MessageSearchHit } from "@/client/api";
import { Failure, Loading } from "@/components/ui/feedback";
import { cn } from "@/lib/utils";
import { highlightParts, searchSourceLabel, searchTerm } from "./message-search";
import type { MessageSearchView } from "./use-message-search";

export function messageSearchHitKey(hit: MessageSearchHit) {
  return `${hit.sessionId}/${hit.messageId}`;
}

/** Results shown in place of the session list while the sidebar search is active. */
export function MessageSearchResults({ search, opening, open, mobile = false }: {
  search: MessageSearchView;
  /** Key of the hit whose message is being read. */
  opening?: string;
  open: (hit: MessageSearchHit) => void;
  mobile?: boolean;
}) {
  const term = searchTerm(search.query);
  const muted = "text-[#676c6c] dark:text-[#adadad]";
  if (!term) {
    return (
      <div data-testid="sidebar-search-idle" className={cn("flex flex-col items-center gap-2.5 text-center", mobile ? "pt-20 text-[15px]" : "py-8 text-[13px]", muted)}>
        <Search aria-hidden="true" className="size-6" strokeWidth={1.65} />
        搜索消息
      </div>
    );
  }
  if (search.error) return <div className={mobile ? "px-5" : "px-2 py-2"}><Failure message={search.error} /></div>;
  if (!search.hits.length) {
    return search.searching
      ? <Loading page />
      : <p data-testid="sidebar-search-empty" role="status" className={cn("text-center", mobile ? "pt-20 text-[15px]" : "py-8 text-[13px]", muted)}>没有结果</p>;
  }
  return (
    <ul data-testid="sidebar-search-results" aria-label="消息搜索结果" aria-busy={search.searching || undefined} className={cn("flex min-w-0 flex-col", mobile ? "px-2.5" : "gap-0.5")}>
      {search.hits.map((hit) => {
        const key = messageSearchHitKey(hit);
        const busy = opening === key;
        const source = searchSourceLabel(hit);
        return (
          <li key={key} className="min-w-0 border-b border-black/8 last:border-b-0 dark:border-white/10">
            <button type="button" data-testid={`sidebar-search-hit-${hit.messageId || hit.sessionId}`} aria-busy={busy || undefined}
              onClick={() => open(hit)}
              className={cn("flex w-full min-w-0 items-center gap-2.5 text-start outline-none hover:bg-[#eaeaeb] focus-visible:ring-2 focus-visible:ring-sky-700/60 dark:hover:bg-[#2c2c2e] dark:focus-visible:ring-sky-400/60",
                mobile ? "rounded-[18px] px-3.5 py-[15px]" : "rounded-[12px] px-2 py-1.5")}>
              <span className={cn("flex min-w-0 flex-1 flex-col", mobile ? "gap-[3px]" : "gap-0.5")}>
                <span className={cn("line-clamp-2 wrap-anywhere", mobile ? "text-[17px] leading-[21px]" : "text-[14px] leading-5", muted)}>
                  {highlightParts(hit.snippet, term).map((part, index) => part.match
                    ? <strong key={index} className="font-semibold text-[#101010] dark:text-[#f4f4f4]">{part.text}</strong>
                    : <span key={index}>{part.text}</span>)}
                </span>
                <span className={cn("truncate", mobile ? "text-[15px] leading-[18px] font-semibold" : "text-[12px] leading-4", muted)}>{source}</span>
              </span>
              {busy && <LoaderCircle aria-label="正在定位" className={cn("size-4 shrink-0 motion-safe:animate-spin", muted)} />}
            </button>
          </li>
        );
      })}
    </ul>
  );
}

/** What the sidebars need from the page-wide search: the query, the hit being opened and how to open one. */
export type SidebarSearch = {
  search: MessageSearchView;
  opening?: string;
  notice: string;
  /** Reads the hit's message and calls `close` once it can be shown. */
  open: (hit: MessageSearchHit, close: () => void) => void;
  /** Drops a hit that is still being read. */
  dismiss: () => void;
};
