import { useState } from "react";
import type { ReactNode } from "react";
import { DialogPaneProvider } from "@/components/ui/dialog-pane";
import type { Session } from "@/client/api";
import { Glyph } from "@/components/ui/glyph";
import { barButton, barMenuIcon, DesktopBar } from "@/components/ui/desktop-bar";
import { SplitToggle } from "@/components/ui/split-toggle";
import { AppMenuButton } from "@/features/apps/app-desktop-menu";
import { AppStage } from "@/features/apps/app-frame-shell";
import { term } from "@/lib/skin-theme";

/**
 * An app on the desktop: it covers the page beside the rail, which stays as it is underneath, so 关闭 shows that page
 * again where it was left.
 */
export function AppPage({ app, split, toggleSplit, back, children }: {
  app: Session; split: boolean; toggleSplit: () => void; back: () => void; children?: ReactNode;
}) {
  const [pane, setPane] = useState<HTMLElement | null>(null);
  const title = app.title || `未命名${term.app}`;
  return <DialogPaneProvider value={pane}><section ref={setPane} data-testid="desktop-app" aria-labelledby="desktop-app-title"
    className="relative flex size-full min-h-0 min-w-0 flex-col overflow-hidden bg-background motion-safe:animate-[sprout-page-in_120ms_cubic-bezier(.15,1,.4,1)]">
    <DesktopBar lead={<SplitToggle split={split} toggle={toggleSplit} />} title={title} titleID="desktop-app-title" close={back} closeLabel={`关闭${term.app}`}>
      <AppMenuButton app={{ id: app.id, title }}>
        <button type="button" aria-label={`${term.app}选项`} title={`${term.app}选项`} className={barButton}>{barMenuIcon}</button>
      </AppMenuButton>
    </DesktopBar>
    {children ? <AppStage appID={app.id}>{children}</AppStage>
      : <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-1.5 px-6 pb-16 text-center">
        <Glyph name="folder" size={34} className="text-muted-foreground" />
        <p className="text-base leading-5 font-medium">这个{term.app}还没有页面</p>
      </div>}
  </section></DialogPaneProvider>;
}
