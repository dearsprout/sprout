import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/**
 * 打开并排聊天 while the chat is closed, 最大化 (back to the page alone) while it is open: a window with a
 * thin mark at its left edge, or a wide one while the chat stands there.
 */
export function SplitToggle({ split, toggle, className }: { split: boolean; toggle: () => void; className?: string }) {
  const label = split ? "最大化" : "打开并排聊天";
  return (
    <Button type="button" variant="quiet" size="icon" aria-label={label} title={`${label} ⌘\\`} aria-pressed={split}
      className={cn("size-9 rounded-full text-[#696a6d] hover:bg-black/5 dark:text-[#a5a5a8] dark:hover:bg-white/8", className)}
      onClick={toggle}>
      <svg viewBox="0 0 24 24" aria-hidden="true" className="size-6!">
        <rect x="2.3" y="4.3" width="19.4" height="15.4" rx="4.4" fill="none" stroke="currentColor" strokeWidth="1.65" />
        <rect y="7.6" height="8.8" fill="currentColor" className="motion-safe:transition-[width,x] motion-safe:duration-200"
          x={split ? 5.4 : 5.8} width={split ? 5.4 : 1.6} rx={split ? 1.5 : 0.8} />
      </svg>
    </Button>
  );
}
