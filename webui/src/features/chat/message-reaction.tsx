import { SmilePlus } from "@/components/ui/icons";
import { Popover } from "radix-ui";
import { lazy, Suspense, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { cn } from "@/lib/utils";

const EmojiPicker = lazy(() => import("./emoji-picker"));

// Share the iOS quick choices.
export const quickReactions: readonly string[] = ["👍", "❤️", "😂", "😮", "😢", "🙏", "🔥", "🎉"];

/** Every emoji; choosing the current one takes it back. */
export function MoreReactions({ selected, onReact, close }: { selected?: string; onReact: (emoji: string) => Promise<void>; close: () => void }) {
  return <Suspense fallback={null}><EmojiPicker selected={selected} close={close} choose={(emoji) => onReact(emoji === selected ? "" : emoji)} /></Suspense>;
}

export function MessageReactionPicker({ selected, onReact }: {
  selected?: string;
  onReact: (emoji: string) => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  const [more, setMore] = useState(false);
  const [pending, setPending] = useState(false);
  const [failed, setFailed] = useState(false);
  const submitting = useRef(false);
  const choices = selected && !quickReactions.includes(selected) ? [...quickReactions, selected] : quickReactions;

  async function choose(emoji: string) {
    if (submitting.current) return;
    submitting.current = true;
    setPending(true);
    setFailed(false);
    try {
      await onReact(emoji === selected ? "" : emoji);
      setOpen(false);
    } catch {
      setFailed(true);
    } finally {
      submitting.current = false;
      setPending(false);
    }
  }

  return <><Popover.Root open={open} onOpenChange={setOpen}>
    <Popover.Trigger asChild>
      <Button type="button" variant="quiet" size="icon" className="size-7 rounded-full text-[#686a6d] hover:bg-black/5 dark:text-[#adadad]" aria-label="留下心情" title="留下心情">
        <SmilePlus aria-hidden="true" className="size-4" strokeWidth={1.65} />
      </Button>
    </Popover.Trigger>
    <Popover.Portal>
      <Popover.Content side="top" align="start" sideOffset={6} collisionPadding={12} aria-label="消息表态"
        aria-busy={pending || undefined}
        className="sprout-menu z-60 max-w-[calc(100vw-24px)] rounded-2xl border border-black/8 bg-white p-1 shadow-lg dark:border-white/14 dark:bg-[#262626]">
        <div className="flex flex-wrap">
          {choices.map((emoji) => <Button key={emoji} type="button" variant="quiet" size="icon"
            className={cn("size-9 rounded-full text-lg", emoji === selected && "bg-black/8 dark:bg-white/14")}
            aria-label={`${emoji === selected ? "取消回应" : "回应"} ${emoji}`} aria-pressed={emoji === selected}
            disabled={pending} onClick={() => void choose(emoji)}>
            {emoji}
          </Button>)}
          <Button type="button" variant="quiet" size="icon" aria-label="更多表情" disabled={pending} onClick={() => { setOpen(false); setMore(true); }}><Glyph name="plus" size={18} /></Button>
        </div>
        {failed && <p role="alert" className="px-2 py-1 text-xs text-muted-foreground">表态未确认，请重试。</p>}
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>
    {more && <MoreReactions selected={selected} onReact={onReact} close={() => setMore(false)} />}
  </>;
}
