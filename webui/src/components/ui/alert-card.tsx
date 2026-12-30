import { useState } from "react";
import type { ComponentProps, FormEvent, ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { cardOverlay, desktopCard } from "@/components/ui/desktop-card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { glassSurface } from "@/components/ui/glass";
import { isPhone } from "@/lib/phone";
import { cn } from "@/lib/utils";

const capsule = "min-w-0 rounded-full";

/**
 * iOS `.alert`: a small card in the middle of the screen that says one thing or asks for a name. With an `action` it has
 * two buttons, without one a single 好. Mounted while open. `locked` keeps it open during work. The desktop draws it as
 * one of its cards, with 36 px buttons: side by side for a warning, at the end for a name.
 */
export function AlertCard({ title, message, close, action, submit, locked = false, onOpenAutoFocus, onCloseAutoFocus, children, ...props }: {
  title: string; message?: string; close: () => void;
  action?: { label: string; danger?: boolean; disabled?: boolean };
  submit?: (event: FormEvent) => void;
  locked?: boolean; children?: ReactNode; "data-testid"?: string;
} & Pick<ComponentProps<typeof DialogContent>, "onOpenAutoFocus" | "onCloseAutoFocus">) {
  const [phone] = useState(isPhone);
  const button = cn(capsule, !phone && "h-9 px-4 text-[14px]");
  return <Dialog open onOpenChange={(open) => { if (!open && !locked) close(); }}>
    <DialogContent showCloseButton={false} data-testid={props["data-testid"]} onOpenAutoFocus={onOpenAutoFocus} onCloseAutoFocus={onCloseAutoFocus} overlayProps={phone ? undefined : cardOverlay}
      className={phone ? cn(glassSurface, "max-w-[340px] rounded-[30px] bg-white/90 p-5 text-base shadow-xl dark:bg-[#262626]/95")
        : cn(desktopCard, "max-w-[416px] gap-4 p-6")}>
      <DialogHeader>
        <DialogTitle className="pr-0 text-lg leading-6 wrap-anywhere">{title}</DialogTitle>
        <DialogDescription className={message ? "text-[15px] leading-5 wrap-anywhere" : "sr-only"}>{message ?? title}</DialogDescription>
      </DialogHeader>
      {action ? <form className="flex flex-col gap-4" onSubmit={(event) => { event.preventDefault(); submit?.(event); }}>
        {children}
        <div className={phone ? "grid grid-cols-2 gap-2" : action.danger ? "mt-2 grid grid-cols-2 gap-3" : "flex justify-end gap-2"}>
          <Button type="button" size="lg" variant="secondary" className={button} disabled={locked} data-alert-cancel="" onClick={close}>取消</Button>
          <Button type="submit" size="lg" variant={action.danger && phone ? "secondary" : "default"} disabled={action.disabled || locked} aria-busy={locked}
            className={cn(button, action.danger && (phone ? "text-[#b3263a] dark:text-[#ff5a66]" : "bg-[#d0293f] text-white hover:bg-[#d0293f]/90 dark:bg-[#d93a4e]"))}>{action.label}</Button>
        </div>
      </form> : <>
        {children}
        <Button type="button" size="lg" variant="secondary" className={cn(button, "w-full")} autoFocus onClick={close}>好</Button>
      </>}
    </DialogContent>
  </Dialog>;
}
