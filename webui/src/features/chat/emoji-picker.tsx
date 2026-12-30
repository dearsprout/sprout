import { useRef, useState } from "react";
import { Failure } from "@/components/ui/feedback";
import { isPhone } from "@/lib/phone";
import { DetentSheet } from "@/components/ui/detent-sheet";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { searchEmoji } from "./emoji-catalog";

export default function EmojiPicker({ selected, choose, close }: {
  selected?: string; choose: (emoji: string) => Promise<void>; close: () => void;
}) {
  const [query, setQuery] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const saving = useRef(false);
  const [phone] = useState(isPhone);
  const groups = searchEmoji(query);
  async function select(emoji: string) {
    if (saving.current) return;
    saving.current = true; setPending(true); setError("");
    try { await choose(emoji); close(); }
    catch { setError("表态未确认，请重试。"); }
    finally { saving.current = false; setPending(false); }
  }
  const search = <Input type="search" aria-label="搜索表情" placeholder="搜索表情" value={query} onChange={(event) => setQuery(event.target.value)}
    className={phone ? "h-11 rounded-full border-0 bg-black/5 px-4 text-[17px] shadow-none dark:bg-white/8" : undefined} />;
  const list = <>
    {groups.map((group) => <section key={group.title} aria-label={group.title} className="mb-4">
      <h3 className="mb-2 text-sm font-semibold text-muted-foreground">{group.title}</h3>
      <div className="grid grid-cols-7 gap-1">{group.items.map((item) => <button key={item.emoji} type="button" title={item.name}
        aria-label={item.name} aria-pressed={selected === item.emoji} disabled={pending} onClick={() => void select(item.emoji)}
        className={cn("grid min-h-11 min-w-0 place-items-center rounded-full text-[28px] hover:bg-black/5 focus-visible:outline-2 disabled:opacity-50 dark:hover:bg-white/10", selected === item.emoji && "bg-black/8 dark:bg-white/14")}>{item.emoji}</button>)}</div>
    </section>)}
    {!groups.length && <p role="status" className="py-10 text-center text-muted-foreground">找不到任何表情</p>}
  </>;
  if (phone) return <DetentSheet title="心情" description="选择回应表情" close={close} closeLabel="关闭" rest={0.5} locked={pending} data-testid="emoji-picker">
    <div className="flex flex-col gap-4 px-4 pt-[24px] pb-[max(20px,env(safe-area-inset-bottom))]" aria-busy={pending}>
      <p aria-hidden="true" className="text-center text-[17px] leading-[22px] font-semibold">心情</p>
      {search}
      {error && <Failure message={error} />}
      <div>{list}</div>
    </div>
  </DetentSheet>;
  return <Dialog open onOpenChange={(open) => { if (!open && !pending) close(); }}>
    <DialogContent showCloseButton={!pending} className="flex max-h-[78dvh] max-w-[420px] flex-col overflow-hidden">
      <DialogHeader><DialogTitle>心情</DialogTitle><DialogDescription className="sr-only">选择回应表情</DialogDescription></DialogHeader>
      {search}
      {error && <Failure message={error} />}
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain" aria-busy={pending}>{list}</div>
    </DialogContent>
  </Dialog>;
}
