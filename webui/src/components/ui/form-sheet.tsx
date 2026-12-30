import { useId, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { sheetAction } from "@/components/ui/bottom-sheet";
import { isPhone } from "@/lib/phone";
import { Button } from "@/components/ui/button";
import { DetentSheet, groupedCanvas } from "@/components/ui/detent-sheet";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Glyph } from "@/components/ui/glyph";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";

const barButton = "h-11 justify-self-start rounded-full px-4 text-[17px] font-normal";

/**
 * A form or a small page of its own. Phones: iOS `NavigationStack` in a sheet as high as its content, with the title in a bar at the
 * top, between 取消 and the action, or before the round close button when there is nothing to send. Wide screens: a dialog with its buttons at the bottom. Mounted while open.
 */
export function FormSheet({ title, description, note = false, close, back, action, submit, locked = false, rest = "content", wide, grouped = false, children, ...props }: {
  title: string; description: string;
  /** Phones show the description too; iOS leaves most of them out. */
  note?: boolean;
  close: () => void;
  /** A page inside the sheet: goes to the one before. */
  back?: () => void;
  /** The button that sends the form. */
  action?: { label: string; disabled?: boolean; testID?: string };
  submit?: (event: FormEvent) => void;
  locked?: boolean;
  /** The phone sheet's height, see `DetentSheet`. */
  rest?: number | "content";
  /** Classes of the wide dialog. */
  wide?: string;
  /** For a page of cards, on iOS `Token.grouped`. */
  grouped?: boolean;
  children: ReactNode; "data-testid"?: string;
}) {
  const [phone] = useState(isPhone);
  const form = useId();
  const body = submit ? <form id={form} className="flex flex-col gap-4" onSubmit={submit}>{children}</form> : children;
  const send = action && <Button type="submit" form={form} disabled={action.disabled} data-testid={action.testID}
    className={phone ? cn(barButton, "justify-self-end bg-[#0264d4] font-semibold text-white disabled:bg-[#e5e5e5] disabled:text-[#676c6c] disabled:opacity-100 dark:bg-[#1477e6] dark:disabled:bg-[#3a3a3a] dark:disabled:text-[#adadad]") : undefined}>{action.label}</Button>;
  if (!phone) return <Dialog open onOpenChange={(open) => { if (!open && !locked) close(); }}>
    <DialogContent showCloseButton={!locked} className={cn(wide, grouped && groupedCanvas)} data-testid={props["data-testid"]}>
      <DialogHeader>
        <DialogTitle className="flex items-center gap-2">{back && <BackButton back={back} locked={locked} />}{title}</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
      </DialogHeader>
      {body}
      {send && <DialogFooter>
        <Button type="button" variant="outline" disabled={locked} onClick={close}>取消</Button>
        {send}
      </DialogFooter>}
    </DialogContent>
  </Dialog>;
  return <DetentSheet title={title} description={description} close={close} closeLabel={action ? undefined : "关闭"} rest={rest} grouped={grouped} locked={locked} data-testid={props["data-testid"]}
    header={<div className={cn("absolute inset-x-0 top-0 z-10 grid h-[68px] grid-cols-[1fr_minmax(0,auto)_1fr] items-center gap-2 bg-linear-to-b from-75% px-4 pt-1 dark:from-[#1c1c1e] dark:to-[#1c1c1e]/0", grouped ? "from-[#f2f2f4] to-[#f2f2f4]/0" : "from-[#fcfcfc] to-[#fcfcfc]/0")}>
      {send && <Button type="button" variant="glass" className={barButton} disabled={locked} onClick={close}>取消</Button>}
      {!send && back && <BackButton back={back} locked={locked} />}
      <p aria-hidden="true" className="col-start-2 truncate text-center text-[17px] leading-[22px] font-semibold">{title}</p>
      {send}
    </div>}>
    <div className="flex flex-col gap-4 px-5 pt-[78px] pb-[max(24px,env(safe-area-inset-bottom))] text-[15px]">
      {note && <p aria-hidden="true" className="text-[15px] leading-5 text-[#676c6c] dark:text-[#adadad]">{description}</p>}
      {body}
    </div>
  </DetentSheet>;
}

function BackButton({ back, locked }: { back: () => void; locked: boolean }) {
  return <Button type="button" variant="glass" size="icon" className="size-11 justify-self-start rounded-full" aria-label="返回" disabled={locked} onClick={back}><Glyph name="chevron.left" size={20} /></Button>;
}

/** iOS `SectionPromptSheet`: one line of text and the button that takes it, in a half-height sheet that rises with the keyboard. */
export function PromptSheet({ title, detail, label, initial, action = "完成", pending = false, error, selection, close, confirm }: {
  title: string; detail: string; label: string; initial: string; action?: string; pending?: boolean; error?: string;
  /** How much of the text is selected at first; all of it by default. */
  selection?: number;
  close: () => void; confirm: (value: string) => void;
}) {
  const [phone] = useState(isPhone);
  const [value, setValue] = useState(initial);
  const text = value.trim();
  const body = <form className={cn("flex flex-col gap-3.5", phone && "px-[23px] pt-[30px] pb-6")} onSubmit={(event) => { event.preventDefault(); if (text && !pending) confirm(text); }}>
    {phone && <div aria-hidden="true" className="flex flex-col gap-3.5">
      <p className="text-[17px] leading-[22px] font-semibold">{title}</p>
      <p className="text-[17px] leading-[22px] text-[#676c6c] dark:text-[#adadad]">{detail}</p>
    </div>}
    <Input aria-label={label} placeholder={label} value={value} autoFocus disabled={pending} onChange={(event) => setValue(event.target.value)}
      onFocus={(event) => event.target.setSelectionRange(0, selection ?? event.target.value.length)}
      className={phone ? "h-12 rounded-[14px] border-0 bg-black/5 px-3 text-[17px] shadow-none dark:bg-white/8" : undefined} />
    {error && <p role="alert" className="text-[13px] leading-[18px] text-[#c02038] dark:text-[#ff5a66]">{error}</p>}
    <button type="submit" className={sheetAction} disabled={!text || pending} aria-busy={pending}>{action}</button>
  </form>;
  if (phone) return <DetentSheet title={title} description={detail} close={close} rest={0.5} grows={false} locked={pending} data-testid="prompt-sheet">{body}</DetentSheet>;
  return <Dialog open onOpenChange={(open) => { if (!open && !pending) close(); }}>
    <DialogContent showCloseButton={!pending} className="max-w-[420px]" onCloseAutoFocus={(event) => event.preventDefault()}>
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>{detail}</DialogDescription>
      </DialogHeader>
      {body}
    </DialogContent>
  </Dialog>;
}
