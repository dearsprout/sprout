import { ContextMenu, DropdownMenu } from "radix-ui";
import { useRef } from "react";
import type { ReactElement } from "react";
import type { Session } from "@/client/api";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { desktopMenuDanger, desktopMenuPanel, desktopMenuRow } from "@/components/ui/desktop-menu";
import { cn } from "@/lib/utils";
import { OptionIcon, sideChatOptions } from "./lifecycle";
import type { PinMoves, SideChatManagement } from "./lifecycle";

/**
 * A side chat's row in the desktop's chat list: “…” appears at its end under the pointer and opens the menu beside the
 * list; a right click on the row opens the same menu at the pointer.
 */
export function SideChatRowMenu({ session, action, pinMoves, children }: {
  session: Session; action: SideChatManagement["action"]; pinMoves?: PinMoves; children: ReactElement;
}) {
  // Most choices go on in a dialog, which then has the focus.
  const chosen = useRef(false);
  const options = sideChatOptions(session, (item, choice) => { chosen.current = true; action(item, choice); }, pinMoves, true);
  const keepFocus = (event: Event) => { if (chosen.current) event.preventDefault(); chosen.current = false; };
  const rowClass = (type: string) => cn(desktopMenuRow, type === "delete" && desktopMenuDanger);
  const label = `旁聊操作：${session.title || "未命名"}`;
  return <>
    <ContextMenu.Root>
      <ContextMenu.Trigger asChild>{children}</ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content aria-label={label} collisionPadding={8} className={cn(desktopMenuPanel, "w-[222px]")} onCloseAutoFocus={keepFocus}>
          {options.map(({ type, label, icon, select }) => <ContextMenu.Item key={type} className={rowClass(type)} onSelect={select}><OptionIcon icon={icon} />{label}</ContextMenu.Item>)}
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>
        <button type="button" aria-label={label} title="更多"
          className="absolute end-1.5 grid size-7 place-items-center rounded-full text-[#686a6d] opacity-0 outline-none group-hover:opacity-100 hover:bg-black/5 focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-sky-700 data-[state=open]:bg-black/5 data-[state=open]:opacity-100 dark:text-[#adadad] dark:hover:bg-white/10 dark:data-[state=open]:bg-white/10">
          <DesktopIcon name="ellipsis" size={18} />
        </button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content side="right" align="start" sideOffset={6} collisionPadding={8} aria-label={label} className={cn(desktopMenuPanel, "w-[222px]")} onCloseAutoFocus={keepFocus}>
          {options.map(({ type, label, icon, select }) => <DropdownMenu.Item key={type} className={rowClass(type)} onSelect={select}><OptionIcon icon={icon} />{label}</DropdownMenu.Item>)}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  </>;
}
