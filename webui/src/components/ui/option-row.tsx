import { ChevronsUpDown } from "./icons";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

/** A settings row that opens its choices: the current value and up/down arrows on the right, over a native select. */
export function OptionRow({ label, detail, text, value, disabled, id, choose, className, children }: {
  label: string; detail?: string; text?: string; value: string; disabled?: boolean; id?: string;
  choose: (value: string) => void; className?: string; children: ReactNode;
}) {
  return <label className={cn("relative flex min-h-[54px] w-full items-center justify-between gap-3 py-2 text-[17px]", disabled && "opacity-50", className)}>
    <span className="shrink-0">
      <span className="block">{label}</span>
      {detail && <span className="block text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]">{detail}</span>}
    </span>
    <span className="flex min-w-0 items-center gap-1.5 text-[#676c6c] dark:text-[#adadad]" aria-hidden="true">
      <span className="truncate">{text}</span><ChevronsUpDown className="size-3.5 shrink-0" />
    </span>
    <select id={id} aria-label={label} value={value} disabled={disabled} onChange={(event) => choose(event.target.value)}
      className="absolute inset-0 h-full w-full cursor-pointer appearance-none rounded-[21px] opacity-0 focus-visible:bg-white focus-visible:px-[19px] focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-sky-600 disabled:cursor-not-allowed dark:focus-visible:bg-[#323232]">
      {children}
    </select>
  </label>;
}
