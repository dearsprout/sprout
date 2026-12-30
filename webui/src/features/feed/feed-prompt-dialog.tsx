import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { dialogContentMotion, dialogOverlayMotion } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { term } from "@/lib/skin-theme";

/**
 * The desktop 动态 → 调整 (header-button presentation): a centred 512 pt card with
 * 32 pt corners over a 10 % (dark 40 %) dim. The dim fades over 1 s; the card fades over 150 ms while its surface grows
 * from 95 % (ease-out in, ease-in out). The header holds the title, the hint and a 28 pt close; below, a 12-row field
 * and 取消 / 保存 side by side. Save stays off until the text differs; while saving nothing closes the dialog.
 */
export function FeedPromptDialog({ open, initial, close, save }: {
  open: boolean;
  initial: string;
  close: () => void;
  /** Saves the new prompt; throws to keep the dialog open. */
  save: (prompt: string) => Promise<void>;
}) {
  const [value, setValue] = useState(initial);
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  const field = useRef<HTMLTextAreaElement>(null);
  const id = useId();
  const hint = `${id}-hint`;

  useEffect(() => {
    if (!open) return;
    setValue(initial);
    setFailed(false);
    setSaving(false);
  }, [open, initial]);

  const text = value.trim();
  const canSave = !saving && text.length > 0 && text !== initial.trim();

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!canSave) return;
    setSaving(true);
    setFailed(false);
    try {
      await save(text);
      setSaving(false);
      close();
    } catch {
      setSaving(false);
      setFailed(true);
    }
  }

  const blockWhileSaving = (event: Event) => { if (saving) event.preventDefault(); };
  return <DialogPrimitive.Root open={open} onOpenChange={(next) => { if (!next && !saving) close(); }}>
    <DialogPrimitive.Portal>
      <DialogPrimitive.Overlay data-testid="feed-prompt-overlay"
        className={cn("fixed inset-0 z-50 bg-black/10 dark:bg-black/40", dialogOverlayMotion)} />
      <DialogPrimitive.Content aria-describedby={hint} aria-busy={saving || undefined} data-testid="feed-prompt-dialog"
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          const node = field.current;
          if (!node) return;
          node.focus();
          node.setSelectionRange(node.value.length, node.value.length);
        }}
        onEscapeKeyDown={blockWhileSaving} onInteractOutside={blockWhileSaving}
        className={cn("fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-4rem)] w-[calc(100%-4rem)] max-w-[512px] -translate-x-1/2 -translate-y-1/2 flex-col outline-none", dialogContentMotion)}>
        <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden rounded-[32px] bg-[#fcfcfc] text-[#111112] shadow-[0_6px_16px_#11111229,0_8px_32px_#1111121f] dark:bg-[#28292b] dark:text-white">
          <div className="flex shrink-0 items-start gap-2 ps-6 pe-4 pt-4 pb-4">
            <div className="flex min-h-7 flex-1 flex-col justify-center gap-1 text-start">
              <DialogPrimitive.Title className="text-[18px] leading-[26px] font-semibold">{term.feed}版块说明</DialogPrimitive.Title>
              <DialogPrimitive.Description id={hint} className="text-[16px] leading-[22px] text-[#00040996] dark:text-[#f2f7ff87]">
                你的{term.feed}版块由以下指示提供支持。你对此提示做出的任何编辑都将应用于今后的{term.feed}版块帖子。
              </DialogPrimitive.Description>
            </div>
            <DialogPrimitive.Close asChild>
              <button type="button" aria-label="关闭" title="关闭" disabled={saving}
                className="grid size-7 shrink-0 cursor-pointer place-items-center rounded-full bg-white/76 text-[#111112] shadow-[0_2px_8px_#11111214,0_2px_16px_#1111120a] backdrop-blur-[36px] outline-none enabled:hover:brightness-[.99] enabled:active:brightness-[.975] focus-visible:ring-2 focus-visible:ring-sky-700 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-[#383838cc] dark:text-white dark:enabled:active:brightness-90">
                <DesktopIcon name="x" size={20} />
              </button>
            </DialogPrimitive.Close>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto px-6 pb-6">
            <form className="flex flex-col gap-4" onSubmit={(event) => void submit(event)}>
              <label htmlFor={`${id}-field`} className="sr-only">你的{term.feed}版块应该包含什么内容？</label>
              <textarea ref={field} id={`${id}-field`} data-testid="feed-prompt-editor-field" aria-describedby={hint}
                value={value} onChange={(event) => setValue(event.target.value)} rows={12} maxLength={4000} disabled={saving}
                placeholder="添加指示…"
                className="min-h-[120px] w-full min-w-0 resize-none overflow-y-auto rounded-[16px] bg-[#f3f4f5] px-3 py-2.5 text-[14px] leading-5 text-[#111112] outline-none placeholder:text-[#00040996] focus-visible:outline focus-visible:-outline-offset-1 focus-visible:outline-current disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50 dark:bg-[#181819] dark:text-white dark:placeholder:text-[#f2f7ff87] [&::-webkit-scrollbar-track]:my-4" />
              {failed && <p role="alert" className="-mt-1 px-1 text-[13px] leading-[18px] text-[#c4302b] dark:text-[#ff7b72]">无法保存你的{term.feed}版块话题引子。</p>}
              <div data-testid="feed-prompt-editor-actions" className="flex w-full gap-3">
                <button type="button" disabled={saving} onClick={close}
                  className="inline-flex h-9 flex-1 cursor-pointer items-center justify-center rounded-full bg-black/5 px-3.5 text-[14px] leading-5 font-medium text-[#111112] outline-none enabled:hover:brightness-[.975] enabled:active:brightness-[.965] focus-visible:ring-2 focus-visible:ring-sky-700 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-white/12 dark:text-white dark:enabled:hover:brightness-[1.15] dark:enabled:active:brightness-90">
                  取消
                </button>
                <button type="submit" disabled={!canSave}
                  className="inline-flex h-9 flex-1 cursor-pointer items-center justify-center rounded-full bg-[#2c5cb9] px-3.5 text-[14px] leading-5 font-medium text-white outline-offset-2 enabled:hover:brightness-95 enabled:active:brightness-90 focus-visible:outline-2 focus-visible:outline-[#2c5cb9] disabled:cursor-not-allowed disabled:opacity-50 dark:bg-[#3f74d8] dark:enabled:hover:brightness-110 dark:enabled:active:brightness-95">
                  {saving ? "正在保存…" : "保存"}
                </button>
              </div>
            </form>
          </div>
        </div>
      </DialogPrimitive.Content>
    </DialogPrimitive.Portal>
  </DialogPrimitive.Root>;
}
