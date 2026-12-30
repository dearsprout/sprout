import { cn } from "@/lib/utils";

/** The system switch: 51 x 31 on phones, 40 x 24 in desktop cards. */
export function Switch({ checked, label, disabled, compact, change }: {
  checked: boolean; label: string; disabled?: boolean; compact?: boolean; change: (checked: boolean) => void;
}) {
  return <button type="button" role="switch" aria-checked={checked} aria-label={label} disabled={disabled} onClick={() => change(!checked)}
    className={cn("shrink-0 rounded-full p-0.5 outline-none focus-visible:ring-2 focus-visible:ring-[#0264d4]/50 disabled:opacity-50 motion-safe:transition-colors motion-safe:duration-200",
      compact ? "h-6 w-10" : "h-[31px] w-[51px]", checked ? "bg-[#0264d4] dark:bg-[#1493ff]" : "bg-black/15 dark:bg-white/20")}>
    <span aria-hidden="true" className={cn("block rounded-full bg-white shadow-[0_2px_5px_#00000026] motion-safe:transition-transform motion-safe:duration-200",
      compact ? "size-5" : "size-[27px]", checked && (compact ? "translate-x-4" : "translate-x-5"))} />
  </button>;
}
