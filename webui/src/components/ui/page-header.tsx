import type { ReactNode, UIEvent } from "react";
import { cn } from "@/lib/utils";

/** How far a page has to scroll until its title has its small size. */
const collapse = 64;

/**
 * A desktop page that scrolls under its title (route header): over the first 64 px the title goes from 34 px
 * to 24, level with the round buttons beside it, and a hairline appears under it. The progress is `--page-scroll`.
 */
export function PageScroll({ children, className, ...props }: { children: ReactNode; className?: string; "data-testid"?: string; inert?: boolean }) {
  function follow({ currentTarget }: UIEvent<HTMLDivElement>) {
    currentTarget.style.setProperty("--page-scroll", String(Math.min(1, Math.max(0, currentTarget.scrollTop / collapse))));
  }
  return <div onScroll={follow} className={cn("overflow-y-auto overscroll-contain [--page-scroll:0]", className)} {...props}>{children}</div>;
}

/** `gutter` is the padding that lines the header up with the page's column; `column` limits its width. */
export function PageHeader({ children, actions, gutter, column, id }: {
  children: ReactNode; actions?: ReactNode; gutter: string; column?: string; id?: string;
}) {
  return <header className={cn("sticky -top-[30px] z-10 shrink-0 bg-[#fcfcfc] pt-[42px] pb-3 dark:bg-[#171717]",
    "after:absolute after:inset-x-0 after:bottom-0 after:h-px after:bg-black/10 after:opacity-(--page-scroll) dark:after:bg-white/10", gutter)}>
    <div className={cn("mx-auto flex w-full items-center justify-between gap-4", column)}>
      <h1 id={id} className="flex min-w-0 origin-left scale-[calc(1-0.294*var(--page-scroll))] items-center text-[34px] leading-[40px] font-medium">{children}</h1>
      {actions && <div className="flex shrink-0 items-center gap-2">{actions}</div>}
    </div>
  </header>;
}
