import { AssistantGlyph } from "@/components/ui/icons";
import { Children, Fragment, isValidElement } from "react";
import type { ReactNode, Ref } from "react";
import { tapHaptic } from "@/lib/haptics";
import { cn } from "@/lib/utils";
import { Button } from "./button";
import { glassSurface, headerCapsule } from "./glass";

/** Buttons at the end of a header: one stands alone, two or more share one glass capsule (iOS `JoinedHeaderSurface`). `desktop` is the white capsule of the desktop header. */
export function HeaderControls({ children, className, desktop = false }: { children: ReactNode; className?: string; desktop?: boolean }) {
  const items = Children.toArray(children).filter(isValidElement);
  const joined = items.length > 1;
  return <div data-testid="header-controls" data-joined={joined || undefined}
    className={cn("pointer-events-auto flex shrink-0", joined && cn(desktop ? cn(headerCapsule, "hover:bg-white dark:hover:bg-[#2a2a2c]") : cn(glassSurface, "bg-white/60 dark:bg-[#262626]/60"), "items-center",
      "[&>:not([data-divider])]:border-transparent! [&>:not([data-divider])]:bg-transparent! [&>:not([data-divider])]:shadow-none! [&>:not([data-divider])]:backdrop-blur-none!"), className)}>
    {items.map((item, index) => <Fragment key={item.key}>
      {index > 0 && <span aria-hidden="true" data-divider="" className="h-[18px] w-px shrink-0 bg-black/12 dark:bg-white/16" />}
      {item}
    </Fragment>)}
  </div>;
}

/** Opens the assistant's details where no avatar is shown to press. */
export function AssistantDetailsButton({ name, open, small = false, ref }: { name: string; open: () => void; small?: boolean; ref?: Ref<HTMLButtonElement> }) {
  return <Button ref={ref} type="button" variant="glass" aria-label="助理详情" title={name || "助理详情"} aria-haspopup="dialog" data-testid="assistant-details"
    onPointerDown={tapHaptic} onClick={open}
    className={cn("bg-white/60 p-0 text-[#101010] dark:bg-[#262626]/60 dark:text-[#f4f4f4]", small ? cn(headerCapsule, "size-9") : "size-11")}>
    <AssistantGlyph aria-hidden="true" className={small ? "size-5.5!" : "size-[26px]!"} strokeWidth={1.7} />
  </Button>;
}
