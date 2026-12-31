import type { ReactNode, Ref } from "react";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { X } from "@/components/ui/icons";
import { cn } from "@/lib/utils";

/** A round quiet button in a desktop bar. */
export const barButton = "grid size-9 shrink-0 place-items-center rounded-full p-0 text-foreground outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50";
export const barMenuIcon = <DesktopIcon name="ellipsis" size={21} />;

/** The bar over an opened app or file on the desktop: `lead`, the name, its tools and menu, then 关闭 at the end. */
export function DesktopBar({ lead, title, titleID, close, closeRef, closeLabel = "关闭", locked = false, className, children }: {
  lead?: ReactNode; title: string; titleID?: string; close: () => void; closeRef?: Ref<HTMLButtonElement>; closeLabel?: string; locked?: boolean;
  className?: string; children?: ReactNode;
}) {
  return <header className={cn("flex h-[60px] shrink-0 items-center gap-1 border-b border-border pe-4", lead ? "ps-2 md:ps-5" : "ps-6", className)}>
    {lead}
    <h1 id={titleID} title={title} className="ms-1.5 min-w-0 flex-1 truncate text-xl font-semibold">{title}</h1>
    {children}
    <button ref={closeRef} type="button" aria-label={closeLabel} title={closeLabel} disabled={locked} className={barButton} onClick={close}>
      <X aria-hidden="true" className="size-icon" strokeWidth={1.7} />
    </button>
  </header>;
}
