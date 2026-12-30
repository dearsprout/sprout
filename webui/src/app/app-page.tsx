import { useState } from "react";
import type { ReactNode } from "react";
import { DialogPaneProvider } from "@/components/ui/dialog-pane";
import type { Session } from "@/client/api";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { barButton, barMenuIcon, DesktopBar } from "@/components/ui/desktop-bar";
import { SplitToggle } from "@/components/ui/split-toggle";
import { AppMenuButton } from "@/features/apps/app-desktop-menu";
import { AppStage } from "@/features/apps/app-frame-shell";
import { term } from "@/lib/skin-theme";

/**
 * An app on the desktop: it covers the page beside the rail, which stays as it is underneath, so 关闭 shows that page
 * again where it was left. `children` is the app's page; without it the app has only its conversation. `refreshes`
 * draws 定时刷新, which an app whose page keeps data offers in its menu.
 */
export function AppPage({ app, split, toggleSplit, back, openChat, refreshes, children }: {
  app: Session; split: boolean; toggleSplit: () => void; back: () => void; openChat: () => void;
  refreshes?: (close: () => void) => ReactNode; children?: ReactNode;
}) {
  const [pane, setPane] = useState<HTMLElement | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const title = app.title || `未命名${term.app}`;
  return <DialogPaneProvider value={pane}><section ref={setPane} data-testid="desktop-app" aria-labelledby="desktop-app-title"
    className="relative flex size-full min-h-0 min-w-0 flex-col overflow-hidden bg-[#fcfcfc] motion-safe:animate-[sprout-page-in_120ms_cubic-bezier(.15,1,.4,1)] dark:bg-[#171717]">
    <DesktopBar lead={<SplitToggle split={split} toggle={toggleSplit} />} title={title} titleID="desktop-app-title" close={back} closeLabel={`关闭${term.app}`}>
      <AppMenuButton app={{ id: app.id, title }} chat={openChat} refreshes={refreshes && (() => setRefreshing(true))}>
        <button type="button" aria-label={`${term.app}选项`} title={`${term.app}选项`} className={barButton}>{barMenuIcon}</button>
      </AppMenuButton>
    </DesktopBar>
    {children ? <AppStage appID={app.id}>{children}</AppStage>
      : <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-1.5 px-6 pb-16 text-center">
        <Glyph name="folder" size={34} className="text-[#686a6d] dark:text-[#adadad]" />
        <p className="text-[15px] leading-5 font-medium">这个{term.app}还没有页面</p>
        <p className="text-[13px] leading-[18px] text-[#686a6d] dark:text-[#adadad]">可以在它的对话里告诉助理想做成什么样。</p>
        <Button type="button" variant="quiet" className="mt-3 h-9 rounded-full bg-[#efefef] px-[15px] text-[13px] font-medium hover:bg-[#e6e6e6] dark:bg-[#2a2a2c]" onClick={openChat}>打开对话</Button>
      </div>}
    {refreshing && refreshes?.(() => setRefreshing(false))}
  </section></DialogPaneProvider>;
}
