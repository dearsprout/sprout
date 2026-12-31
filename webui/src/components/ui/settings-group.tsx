import type { ReactNode } from "react";

/** A row that only acts, and one that only says something, inside a `SettingsGroup`. */
export const settingsAction = "settings-action flex min-h-(--spacing-row) w-full items-center rounded-lg text-start text-base outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50";
export const settingsMessage = "flex min-h-(--spacing-row) items-center text-base";
export const settingsSecondary = "text-muted-foreground";

/** A group in the settings: a white card on the phone, a grey one with smaller type in the desktop window. */
export function SettingsGroup({ title, footer, children }: { title: string; footer?: ReactNode; children: ReactNode }) {
  return <section aria-label={title} className="flex min-w-0 flex-col gap-2 md:gap-1.5">
    <h2 className="settings-heading px-1 text-base font-semibold md:px-0 md:text-muted-foreground">{title}</h2>
    <div className="overflow-hidden settings-panel settings-group rounded-2xl bg-card px-4 py-1.5 md:bg-secondary md:px-[14px]">{children}</div>
    {footer && <p className={`px-1 text-sm ${settingsSecondary}`}>{footer}</p>}
  </section>;
}
