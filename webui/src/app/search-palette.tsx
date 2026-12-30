import { GitFork, MessageCircle, Search, SquareStack, X } from "@/components/ui/icons";
import { useEffect, useRef, useState } from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import type { MessageSearchHit, Session } from "@/client/api";
import { formatDate } from "@/client/format";
import { Failure } from "@/components/ui/feedback";
import { MessageSearchResults } from "@/features/sessions/search-results";
import { searchTerm } from "@/features/sessions/message-search";
import type { MessageSearchView } from "@/features/sessions/use-message-search";
import { cn } from "@/lib/utils";
import { dialogContentMotion, dialogOverlayMotion } from "@/components/ui/dialog";

/**
 * ⌘K search (a 512 pt card with 24 pt corners a quarter of the way down, over a 10% scrim;
 * no rule under the field; 最近访问 rows are 46 pt, the first one selected, ↑↓ move and ↩ opens; ages read “15小时前”).
 * Empty: 最近访问 — the main chat, apps and side chats by last activity. Typing searches messages with the
 * same engine as the sidebar and opens the hit in place. Esc or a click outside closes it. It pops in and out with
 * the same motion as every other dialog, so it stays mounted and follows `shown`.
 */
export function SearchPalette({ shown, search, close, ...rest }: Parameters<typeof PaletteCard>[0] & { shown: boolean }) {
  return (
    <DialogPrimitive.Root open={shown} onOpenChange={(next) => { if (!next) close(); }}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className={cn("fixed inset-0 z-50 bg-black/10 dark:bg-black/40", dialogOverlayMotion)} />
        <DialogPrimitive.Content aria-describedby={undefined} data-testid="search-palette"
          onOpenAutoFocus={(event) => event.preventDefault()}
          onEscapeKeyDown={(event) => { if (search.query) { event.preventDefault(); search.setQuery(""); } }}
          className={cn("fixed start-1/2 top-1/4 z-50 flex max-h-[min(70dvh,560px)] w-[min(512px,calc(100%-32px))] -translate-x-1/2 flex-col overflow-hidden rounded-[24px] bg-[#fcfcfc] shadow-[0_6px_16px_#11111229,0_8px_32px_#1111121f] outline-none dark:bg-[#232325]", dialogContentMotion)}>
          <DialogPrimitive.Title className="sr-only">搜索 Sprout</DialogPrimitive.Title>
          <PaletteCard search={search} close={close} {...rest} />
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

function PaletteCard({ sessions, mainChatID, search, opening, notice, open, select, close }: {
  sessions: Session[];
  mainChatID?: string;
  search: MessageSearchView;
  opening?: string;
  notice?: string;
  open: (hit: MessageSearchHit) => void;
  select: (id: string) => void;
  close: () => void;
}) {
  const field = useRef<HTMLInputElement>(null);
  const term = searchTerm(search.query);
  const recent = sessions
    .filter((session) => !session.archived && (session.id === mainChatID || session.kind === "app" || session.kind === "side_chat"))
    .sort((left, right) => Date.parse(right.updatedAt ?? "") - Date.parse(left.updatedAt ?? ""))
    .slice(0, 6);

  useEffect(() => {
    field.current?.focus();
    search.refresh();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const [active, setActive] = useState(0);
  useEffect(() => { setActive(0); }, [term]);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.defaultPrevented) return;
      if (!term && recent.length && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
        event.preventDefault();
        setActive((index) => (index + (event.key === "ArrowDown" ? 1 : recent.length - 1)) % recent.length);
        return;
      }
      if (!term && event.key === "Enter" && recent[active]) {
        event.preventDefault();
        select(recent[active].id);
        close();
        return;
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [active, close, recent, search, select, term]);

  return (
    <>
        <div className="mt-2 flex h-14 shrink-0 items-center gap-3.5 ps-[26px] pe-5">
          <Search aria-hidden="true" className="size-[18px] text-[#686a6d] dark:text-[#a5a5a8]" strokeWidth={1.8} />
          <input ref={field} type="search" aria-label="搜索" placeholder="搜索" value={search.query}
            onChange={(event) => search.setQuery(event.target.value)}
            className="min-w-0 flex-1 bg-transparent text-[18px] outline-none placeholder:text-[#11111266] dark:placeholder:text-[#8a8a8a] [&::-webkit-search-cancel-button]:appearance-none" />
          {search.query && <button type="button" aria-label="清除" onClick={() => { search.setQuery(""); field.current?.focus(); }}
            className="grid size-6 place-items-center rounded-full bg-black/10 text-[#00040996] hover:bg-black/15 dark:bg-white/14 dark:text-[#adadad]">
            <X aria-hidden="true" className="size-3.5" strokeWidth={2} />
          </button>}
        </div>
        <div className="min-h-0 overflow-y-auto overscroll-contain px-3 pt-2 pb-[11px]">
          {notice && <div className="px-2 pb-2"><Failure message={notice} /></div>}
          {term ? (
            <MessageSearchResults search={search} opening={opening} open={open} />
          ) : (
            <>
              <h3 className="px-[7px] pb-2 text-[13px] leading-[18px] font-medium text-[#696a6d] dark:text-[#a5a5a8]">最近访问</h3>
              {recent.length ? (
                <ul role="listbox" aria-label="最近访问" className="flex flex-col">
                  {recent.map((session, index) => {
                    const Icon = session.kind === "app" ? SquareStack : session.kind === "side_chat" ? GitFork : MessageCircle;
                    const title = session.id === mainChatID ? "主聊天" : session.title || "未命名";
                    return (
                      <li key={session.id} role="option" aria-selected={index === active}>
                        <button type="button" onClick={() => { select(session.id); close(); }} onMouseMove={() => setActive(index)}
                          className={cn("flex h-[46px] w-full min-w-0 items-center gap-3 rounded-[12px] px-3 text-start outline-none",
                            index === active ? "bg-[#f3f4f5] dark:bg-[#28292b]" : undefined)}>
                          <Icon aria-hidden="true" className="size-5 shrink-0 text-[#111112] dark:text-[#f2f2f4]" strokeWidth={1.65} />
                          {/* The title, then the last message in grey on the same line, then its age. */}
                          <span className="flex min-w-0 flex-1 items-baseline gap-2">
                            <span className="max-w-[60%] shrink-0 truncate text-[16px] leading-[22px]">{title}</span>
                            {session.lastMessage?.text && <span className="min-w-0 flex-1 truncate text-[14px] leading-5 text-[#65676a] dark:text-[#a5a5a8]">{session.lastMessage.text}</span>}
                          </span>
                          {session.lastMessage && <time dateTime={session.lastMessage.createdAt} title={formatDate(session.lastMessage.createdAt)} className="shrink-0 text-[14px] text-[#65676a] dark:text-[#a5a5a8]">{relativeAge(session.lastMessage.createdAt)}</time>}
                        </button>
                      </li>
                    );
                  })}
                </ul>
              ) : <p className="px-2.5 py-6 text-center text-[13px] text-[#00040996] dark:text-[#adadad]">还没有可以回访的对话</p>}
            </>
          )}
        </div>
    </>
  );
}

/** The ages in search: 刚刚, 5分钟前, 15小时前, 2天前, then the date. */
function relativeAge(value: string, now = Date.now()) {
  const at = Date.parse(value);
  if (!Number.isFinite(at)) return "";
  const seconds = Math.max(0, (now - at) / 1000);
  if (seconds < 60) return "刚刚";
  if (seconds < 3600) return `${Math.floor(seconds / 60)}分钟前`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)}小时前`;
  if (seconds < 7 * 86_400) return `${Math.floor(seconds / 86_400)}天前`;
  return new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" }).format(at);
}
