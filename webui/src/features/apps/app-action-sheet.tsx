import { useRef } from "react";
import type { ReactNode } from "react";
import { useSheetDrag } from "@/components/ui/bottom-sheet";
import { Dialog, DialogContent, DialogDescription, DialogTitle, sheetContentMotion, sheetOverlayMotion } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { term } from "@/lib/skin-theme";

export type SheetAction = { id: string; title: string; icon: ReactNode; destructive?: boolean; run: () => void;
  /** Runs inside the tap instead: a file picker opens only from the tap itself. */
  immediate?: boolean; disabled?: boolean };

/**
 * iOS `AppActionSheet`: the app menu as a bottom sheet drawn like the composer's add panel, one card of 52 pt
 * rows and 删除 in its own card below. The chosen action runs once the sheet has gone, as on iOS, so a dialog it
 * opens does not compete with the closing sheet for focus.
 */
export function AppActionSheet({ open, onOpenChange, title, description = `选择要对这个${term.app}执行的操作`, actions }: {
  open: boolean; onOpenChange: (open: boolean) => void; title: string; description?: string;
  actions: readonly SheetAction[];
}) {
  const pending = useRef<() => void>(undefined);
  const drag = useSheetDrag(() => onOpenChange(false));
  const regular = actions.filter((action) => !action.destructive);
  const destructive = actions.filter((action) => action.destructive);
  const choose = (action: SheetAction) => {
    if (action.immediate) action.run();
    else pending.current = action.run;
    onOpenChange(false);
  };
  return <Dialog open={open} onOpenChange={onOpenChange}>
    <DialogContent motion={false} showCloseButton={false} data-testid="app-action-sheet" {...drag}
      overlayProps={{ className: cn("bg-black/20 dark:bg-black/45", sheetOverlayMotion) }}
      onOpenAutoFocus={(event) => {
        event.preventDefault();
        if (event.currentTarget instanceof HTMLElement) event.currentTarget.focus({ preventScroll: true });
      }}
      onCloseAutoFocus={(event) => {
        const run = pending.current;
        pending.current = undefined;
        if (!run) return;
        event.preventDefault();
        run();
      }}
      className={cn("inset-x-0 top-auto bottom-0 left-0 flex w-full max-w-none translate-x-0 translate-y-0 flex-col gap-3 rounded-t-4xl rounded-b-none bg-popover px-3.5 pt-[22px] pb-[calc(8px+env(safe-area-inset-bottom))] shadow-[0_-2px_24px_#00000014] ring-0 touch-none",
        sheetContentMotion)}>
      <DialogTitle className="sr-only">{title}</DialogTitle>
      <DialogDescription className="sr-only">{description}</DialogDescription>
      {regular.length > 0 && <Card actions={regular} choose={choose} />}
      {destructive.length > 0 && <Card actions={destructive} choose={choose} />}
    </DialogContent>
  </Dialog>;
}

function Card({ actions, choose }: { actions: readonly SheetAction[]; choose: (action: SheetAction) => void }) {
  return <div role="group" className="overflow-hidden rounded-2xl bg-[#eaeaec]/40 dark:bg-[#1f1f1f]/40">
    {actions.map((action, index) => <div key={action.id}>
      {index > 0 && <div aria-hidden="true" className="ms-[49px] h-px bg-black/10 dark:bg-white/12" />}
      <button type="button" disabled={action.disabled} data-testid={`app-action-${action.id}`} onClick={() => choose(action)}
        className={cn("disabled:opacity-40 flex h-[52px] w-full items-center gap-[11px] px-3.5 text-start text-lg outline-none active:bg-accent focus-visible:bg-accent",
          action.destructive ? "text-destructive" : "text-foreground")}>
        <span aria-hidden="true" className="grid w-6 shrink-0 place-items-center">{action.icon}</span>
        <span className="min-w-0 flex-1 truncate">{action.title}</span>
      </button>
    </div>)}
  </div>;
}
