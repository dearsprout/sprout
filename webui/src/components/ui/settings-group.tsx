import type { ReactNode } from "react";

/** A row that only acts, and one that only says something, inside a `SettingsGroup`. */
export const settingsAction = "flex min-h-13 w-full items-center rounded-[10px] text-start text-[16px] outline-none focus-visible:ring-2 focus-visible:ring-sky-700 disabled:opacity-50 md:text-[14px]";
export const settingsMessage = "flex min-h-13 items-center text-[16px] leading-[22px] md:text-[14px] md:leading-[18px]";
export const settingsSecondary = "text-[#686a6d] dark:text-[#adadad]";

/** A group in the settings: a white card on the phone, a grey one with smaller type in the desktop window. */
export function SettingsGroup({ title, footer, children }: { title: string; footer?: ReactNode; children: ReactNode }) {
  return <section aria-label={title} className="flex min-w-0 flex-col gap-2 md:gap-1.5">
    <h2 className="px-1 text-[15px] font-semibold md:px-0 md:text-[14px] md:leading-5 md:text-[#696a6d] dark:md:text-[#adadad]">{title}</h2>
    <div className="overflow-hidden rounded-[21px] bg-white px-4 py-1.5 md:rounded-[16px] md:bg-[#efefef] md:px-[14px] dark:bg-[#262626] dark:md:bg-[#2a2a2c]">{children}</div>
    {footer && <p className={`px-1 text-[13px] leading-[18px] ${settingsSecondary}`}>{footer}</p>}
  </section>;
}
