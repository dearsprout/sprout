import { AssistantGlyph } from "@/components/ui/icons";
import { useRef, useState } from "react";
import { DropdownMenu } from "radix-ui";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { cn } from "@/lib/utils";

export const assistantRenamePrompt = "给你改个名字，叫";
/** The avatar is generated in conversation; there is no manual upload on any client. */
export const assistantAvatarPrompt = "把助理形象改成";

/** The desktop 助理形象选项: 225 pt wide, 36 pt rows, a 14 pt icon 13.5 pt in and the label at 39 pt. */
const desktopRow = "flex h-9 cursor-default items-center gap-[10.5px] rounded-[10px] ps-[13px] pe-3 text-[14px] leading-5 outline-hidden data-highlighted:bg-black/5 dark:data-highlighted:bg-white/10 data-disabled:text-[#797d7d] dark:data-disabled:text-[#adadad]";

const row = "flex h-12 cursor-default items-center gap-3 rounded-[16px] px-3 text-[15px] outline-hidden data-highlighted:bg-black/5 dark:data-highlighted:bg-white/9 data-disabled:text-[#797d7d] dark:data-disabled:text-[#adadad]";

export function AppearanceMenu({ chooseAvatar, editName, container, className, desktop = false }: {
  chooseAvatar: () => void;
  editName: () => void;
  container?: HTMLElement | null;
  className?: string;
  /** The desktop panel: a 33 × 32 pt white button with the pencil, and a compact menu with icons. */
  desktop?: boolean;
}) {
  const navigate = useRef(false);
  const [open, setOpen] = useState(false);
  const touch = useRef(false);

  function select(action: () => void) {
    navigate.current = true;
    action();
  }

  return (
    <DropdownMenu.Root modal={false} open={open} onOpenChange={(next) => {
      if (next) navigate.current = false;
      setOpen(next);
    }}>
      <DropdownMenu.Trigger asChild>
        <Button type="button" variant="glass" size="icon" aria-label="编辑助理" title="编辑助理"
          onPointerDown={(event) => {
            touch.current = event.pointerType === "touch";
            if (touch.current) event.preventDefault();
          }}
          onClick={() => {
            // WebKit can close a menu opened on touch-down before the tap ends.
            if (!touch.current) return;
            touch.current = false;
            navigate.current = false;
            setOpen((previous) => !previous);
          }}
          className={cn(desktop
            ? "h-8 w-[33px] bg-white text-[#111112] shadow-[0_2px_8px_#11111214] dark:bg-[#262626] dark:text-[#f4f4f4]"
            : "size-8 bg-white/85 dark:bg-[#262626]/85 text-[#101010] dark:text-[#f4f4f4]", className)}>
          {desktop ? <DesktopIcon name="pencil" size={13} /> : <Glyph name="edit" size={18} />}
        </Button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal container={container ?? undefined}>
        <DropdownMenu.Content sideOffset={7} collisionPadding={12} aria-label="编辑助理"
          onCloseAutoFocus={(event) => { if (navigate.current) event.preventDefault(); }}
          className={desktop
            ? "z-50 w-[225px] rounded-[16px] border border-black/5 bg-white p-1.5 text-[#111112] shadow-[0_4px_12px_#1111121f,0_6px_24px_#11111214] motion-safe:animate-[sprout-menu-in_150ms_cubic-bezier(.15,1,.4,1)] dark:border-white/10 dark:bg-[#2a2a2c] dark:text-[#f4f4f4]"
            : "sprout-menu z-50 w-56 rounded-[22px] border border-black/10 dark:border-white/14 bg-white/95 dark:bg-[#262626]/95 p-1.5 text-[#101010] dark:text-[#f4f4f4] shadow-xl backdrop-blur-lg"}>
          <DropdownMenu.Item className={desktop ? desktopRow : row} onSelect={() => select(chooseAvatar)}>
            {desktop ? <DesktopIcon name="assistant" size={15.5} /> : <AssistantGlyph aria-hidden="true" className="size-5" strokeWidth={1.8} />} 更换助理形象
          </DropdownMenu.Item>
          <DropdownMenu.Item className={desktop ? desktopRow : row} onSelect={() => select(editName)}>
            {desktop ? <DesktopIcon name="pencil" size={15.5} /> : <Glyph name="edit" size={22} />} 编辑名称
          </DropdownMenu.Item>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}
