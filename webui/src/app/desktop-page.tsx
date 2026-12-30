import { useState } from "react";
import type { ReactNode } from "react";
import { DialogPaneProvider } from "@/components/ui/dialog-pane";
import { PageHeader, PageScroll } from "@/components/ui/page-header";
import { SplitToggle } from "@/components/ui/split-toggle";

/**
 * A full desktop page beside the rail (动态 / 灵感 / 目标 are pages, not dialogs).
 * Top left holds 打开并排聊天 (36 px, 20 from the rail, 14 from the top). The title is at the left of a 768 px column
 * centred in the content; actions are 36 px circles at the column's right edge. Margins are 64 px each side from a
 * 768 px window (16 below) and stay the same while the side-by-side chat takes 480 px, so the column narrows instead.
 */
export function DesktopPage({ id, title, description, actions, split, toggleSplit, children }: {
  id: string;
  title: string;
  description?: ReactNode;
  actions?: ReactNode;
  split: boolean;
  toggleSplit: () => void;
  children: ReactNode;
}) {
  const [pane, setPane] = useState<HTMLElement | null>(null);
  return (
    <DialogPaneProvider value={pane}><section ref={setPane} data-testid={`desktop-page-${id}`} aria-labelledby={`page-title-${id}`}
      className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden motion-safe:animate-[sprout-page-in_120ms_cubic-bezier(.15,1,.4,1)]">
      <SplitToggle split={split} toggle={toggleSplit} className="absolute start-2 top-3.5 z-20 md:start-5" />
      <PageScroll className="min-h-0 flex-1">
        <PageHeader id={`page-title-${id}`} actions={actions} gutter="px-4 md:px-16" column="max-w-[768px]">{title}</PageHeader>
        <div className="px-4 pt-1 pb-8 md:px-16 md:pb-10"><div className="mx-auto flex w-full max-w-[768px] flex-col">
          {description && <p className="mb-6 text-[16px] leading-[22px] text-[#111112] opacity-[calc(1-var(--page-scroll))] dark:text-[#f2f2f4]">{description}</p>}
          {children}
        </div></div>
      </PageScroll>
    </section></DialogPaneProvider>
  );
}
