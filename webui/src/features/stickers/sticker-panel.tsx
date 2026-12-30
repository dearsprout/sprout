import { Plus, StarOff } from "@/components/ui/icons";
import { ContextMenu, Popover } from "radix-ui";
import { useRef } from "react";
import type { ReactNode, RefObject } from "react";
import { api } from "@/client/api";
import type { Sticker } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Spinner } from "@/components/ui/bottom-sheet";
import { Loading, PageLoadError } from "@/components/ui/feedback";
import { Glyph } from "@/components/ui/glyph";
import { PressMenu, pressable, pressMenuDestructive, pressMenuRow } from "@/components/ui/press-menu";
import { cn } from "@/lib/utils";
import { addStickers, deleteSticker, loadStickers, setStickerFavorite, stickerFiles, useStickers } from "./stickers";

/** The stickers over the desktop's composer (`beside`), as wide as it is. */
export function StickerPopover({ open, onOpenChange, trigger, beside, canSend, send, notify }: {
  open: boolean; onOpenChange: (open: boolean) => void; trigger: ReactNode; beside: RefObject<HTMLElement | null>;
  canSend: boolean; send: (sticker: Sticker) => void; notify: (message: string) => void;
}) {
  return <Popover.Root open={open} onOpenChange={onOpenChange}>
    <Popover.Anchor virtualRef={beside as RefObject<HTMLElement>} />
    <Popover.Trigger asChild>{trigger}</Popover.Trigger>
    <Popover.Portal>
      <Popover.Content side="top" align="start" sideOffset={8} collisionPadding={12} aria-label="表情包" data-testid="sticker-panel"
        className="z-30 h-[min(420px,60dvh)] w-(--radix-popover-trigger-width) rounded-[26px] border border-black/8 bg-[#fcfcfc] shadow-[0_8px_28px_#0000001f] outline-none motion-safe:animate-[sprout-menu-in_180ms_cubic-bezier(.15,1,.4,1)] dark:border-white/12 dark:bg-[#292929]">
        <StickerGrid mobile={false} canSend={canSend} notify={notify} send={(sticker) => { onOpenChange(false); send(sticker); }} />
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>;
}

/** The user's favourite stickers. A tap sends; a long press or right click removes from the favourites or deletes. */
export function StickerGrid({ mobile, canSend, send, notify }: { mobile: boolean; canSend: boolean; send: (sticker: Sticker) => void; notify: (message: string) => void }) {
  const { stickers, adding, failure } = useStickers(true);
  const picker = useRef<HTMLInputElement>(null);
  const shown = stickers?.filter(({ favorite }) => favorite);
  const act = (work: Promise<void>, done?: string) => void work.then(() => { if (done) notify(done); }, (problem: unknown) => notify(errorMessage(problem)));

  return <div className="flex size-full flex-col pt-3.5">
    <h2 className="mb-2.5 shrink-0 text-center text-[16px] leading-5 font-semibold text-[#101010] dark:text-[#f4f4f4]">表情包</h2>
    <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 pb-[max(16px,env(safe-area-inset-bottom))]" onPointerDown={(event) => event.stopPropagation()}>
      {!shown ? failure ? <PageLoadError title="无法读取表情包" message={failure} retry={() => void loadStickers()} /> : <Loading page label="正在读取表情包" />
        : <>
          <ul className={cn("grid gap-2", mobile ? "grid-cols-4" : "grid-cols-[repeat(auto-fill,minmax(84px,1fr))]")}>
            <li><button type="button" aria-label="从相册添加表情包" onClick={() => picker.current?.click()}
              className="grid aspect-square w-full place-items-center rounded-[16px] border-[1.5px] border-dashed border-black/18 text-[#676c6c] outline-none active:bg-black/5 focus-visible:ring-2 focus-visible:ring-sky-700 dark:border-white/22 dark:text-[#adadad] dark:active:bg-white/8">
              <Plus aria-hidden="true" className="size-6" strokeWidth={1.7} /></button></li>
            {Array.from({ length: adding }, (_, index) => <li key={`adding:${index}`} role="status" aria-label="正在添加表情包"
              className="grid aspect-square place-items-center rounded-[16px] bg-black/[0.04] text-[#676c6c] dark:bg-white/[0.06] dark:text-[#adadad]"><Spinner /></li>)}
            {shown.map((sticker) => <li key={sticker.id}><PressMenu lift="tile" label={`${name(sticker)}操作`} items={<>
              <ContextMenu.Item className={pressMenuRow} onSelect={() => act(setStickerFavorite(sticker.id, false), "已取消收藏")}>
                <StarOff aria-hidden="true" className="size-[19px]" strokeWidth={1.7} />取消收藏</ContextMenu.Item>
              <ContextMenu.Item className={cn(pressMenuRow, pressMenuDestructive)} onSelect={() => act(deleteSticker(sticker.id), "已删除")}><Glyph name="trash" size={20} />删除</ContextMenu.Item>
            </>}>
              <button type="button" disabled={!canSend} title={name(sticker)} aria-label={`发送${name(sticker)}`} onClick={() => send(sticker)}
                className={cn(pressable, "grid aspect-square w-full place-items-center rounded-[16px] p-1.5 outline-none hover:bg-black/[0.05] focus-visible:ring-2 focus-visible:ring-sky-700 disabled:opacity-50 dark:hover:bg-white/[0.08]")}>
                <img src={api.stickerURL(sticker.id)} alt="" loading="lazy" draggable={false} style={{ aspectRatio: `${sticker.width} / ${sticker.height}` }}
                  className={cn("rounded-[10px]", sticker.width >= sticker.height ? "w-full" : "h-full")} />
              </button>
            </PressMenu></li>)}
          </ul>
        </>}
    </div>
    <input ref={picker} type="file" accept={stickerFiles} multiple hidden onChange={(event) => {
      const files = [...event.currentTarget.files ?? []];
      event.currentTarget.value = "";
      if (files.length) act(addStickers(files), "已添加到表情包");
    }} />
  </div>;
}

const name = ({ title }: Sticker) => title || "表情包";
