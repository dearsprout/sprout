import { ContextMenu, Popover } from "radix-ui";
import { useState } from "react";
import type { ReactElement } from "react";
import { AlertCard } from "@/components/ui/alert-card";
import { isPhone } from "@/lib/phone";
import { Glyph } from "@/components/ui/glyph";
import { PressMenu, PressMenuDivider, pressMenuDestructive, pressMenuRow } from "@/components/ui/press-menu";
import { cn } from "@/lib/utils";
import { canDownload } from "@/lib/download-file";

export type MediaActions = { copy?: () => void; share: () => void; download: () => void; remove: () => void };

/**
 * The long-press (or right-click) menu of a picture or video, as iOS `mediaActions`: 复制 for pictures, 分享, 下载
 * (left out where the browser cannot), then a red 删除 under a divider. Tiles have no menu button.
 */
export function MediaContextMenu({ actions, children }: { actions: MediaActions; children: ReactElement }) {
  return <PressMenu label="媒体操作" lift="tile" items={<>
    {actions.copy && <ContextMenu.Item className={pressMenuRow} onSelect={actions.copy}><Glyph name="copy" size={18} />复制</ContextMenu.Item>}
    <ContextMenu.Item className={pressMenuRow} onSelect={actions.share}><Glyph name="share" size={18} />分享</ContextMenu.Item>
    {canDownload() && <ContextMenu.Item className={pressMenuRow} onSelect={actions.download}><Glyph name="download" size={18} />下载</ContextMenu.Item>}
    <PressMenuDivider />
    <ContextMenu.Item className={cn(pressMenuRow, pressMenuDestructive)} onSelect={actions.remove}><Glyph name="trash" size={18} />删除</ContextMenu.Item>
  </>}>{children}</PressMenu>;
}

/** 复制: the picture as PNG on the clipboard. The blob is promised so the browser still sees the tap. */
export async function copyImage(blob: Promise<Blob>) {
  const png = blob.then(async (source) => {
    if (source.type === "image/png") return source;
    const bitmap = await createImageBitmap(source);
    const canvas = document.createElement("canvas");
    canvas.width = bitmap.width;
    canvas.height = bitmap.height;
    canvas.getContext("2d")!.drawImage(bitmap, 0, 0);
    bitmap.close();
    return await new Promise<Blob>((resolve, reject) => canvas.toBlob((value) => value ? resolve(value) : reject(new Error("无法复制图片。")), "image/png"));
  });
  if (typeof ClipboardItem === "undefined" || !navigator.clipboard?.write) throw new Error("此浏览器不支持复制图片。");
  await navigator.clipboard.write([new ClipboardItem({ "image/png": png })]);
}

/**
 * 删除文件？ for a picture or video. Phones: iOS `deletionConfirmation`, a small card that grows out of the tile
 * (`data-media={id}`) beside it. Wide screens, or a tile that is gone: an alert.
 */
export function DeleteMediaDialog({ id, busy, error, close, confirm }: { id: string; busy: boolean; error?: string; close: () => void; confirm: () => void }) {
  const [tile] = useState(() => isPhone() ? document.querySelector<HTMLElement>(`[data-media="${CSS.escape(id)}"]`) : null);
  const message = error || "这个文件将永久删除。";
  if (!tile) return <AlertCard title="删除文件？" message={message} close={close} locked={busy} action={{ label: "删除", danger: true }} submit={confirm} />;
  const bounds = tile.getBoundingClientRect();
  return <Popover.Root open modal onOpenChange={(open) => { if (!open && !busy) close(); }}>
    <Popover.Anchor virtualRef={{ current: tile }} />
    <Popover.Portal>
      <Popover.Content role="alertdialog" aria-label="删除文件？" side={bounds.left < window.innerWidth / 3 ? "right" : "left"} sideOffset={8} collisionPadding={12}
        className="z-[85] flex w-[222px] origin-(--radix-popover-content-transform-origin) flex-col gap-[9px] rounded-[24px] bg-[#fcfcfc] p-4 text-[#101010] shadow-[0_12px_40px_#00000038] outline-none motion-safe:data-[state=open]:animate-[sprout-menu-in_240ms_cubic-bezier(0.2,1.1,0.3,1)_both] dark:bg-[#292929] dark:text-[#f4f4f4]">
        <p className="text-[17px] leading-[22px] font-semibold">删除文件？</p>
        <p className="text-[15px] leading-5 text-[#676c6c] dark:text-[#adadad]">{message}</p>
        <button type="button" disabled={busy} aria-busy={busy} onClick={confirm}
          className="mt-2 min-h-11 rounded-full bg-black/6 text-[17px] font-semibold text-[#d70015] disabled:opacity-50 dark:bg-white/10 dark:text-[#ff5a66]">删除</button>
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>;
}
