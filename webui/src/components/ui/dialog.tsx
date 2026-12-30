import * as React from "react"
import { cn } from "@/lib/utils"
import { coverForDialog } from "@/lib/canvas"
import { Dialog as DialogPrimitive } from "radix-ui"

import { Button } from "@/components/ui/button"
import { Glyph } from "@/components/ui/glyph"
import { steadySize } from "./dialog-size"

/**
 * The one pop-up motion every dialog shares: the scrim fades in 240 ms and out in 180 ms
 * and stops catching clicks as soon as it starts to close; the card fades and zooms from 95% in
 * 150 ms, ease-out in and ease-in out. Radix keeps each part mounted until its own animation ends.
 */
export const dialogOverlayMotion =
  "data-[state=closed]:pointer-events-none motion-safe:data-[state=open]:animate-[sprout-fade-in_240ms_ease-out_both] motion-safe:data-[state=closed]:animate-[sprout-fade-out_180ms_ease-in_both]"
export const dialogContentMotion =
  "data-[state=closed]:pointer-events-none motion-safe:data-[state=open]:animate-[sprout-dialog-in_150ms_cubic-bezier(0,0,.2,1)_both] motion-safe:data-[state=closed]:animate-[sprout-dialog-out_150ms_cubic-bezier(.4,0,1,1)_both]"

/**
 * Phone bottom sheets: the sheet rises from the bottom edge and falls back to it; its dim
 * fades in step. Both are tied to the open state so a closing sheet never replays its entrance.
 */
export const sheetOverlayMotion =
  "data-[state=closed]:pointer-events-none motion-safe:data-[state=open]:animate-[sprout-fade-in_320ms_ease-out_both] motion-safe:data-[state=closed]:animate-[sprout-fade-out_220ms_ease-in_both]"
export const sheetContentMotion =
  "data-[state=closed]:pointer-events-none motion-safe:data-[state=open]:animate-[sprout-sheet-in_320ms_cubic-bezier(0.25,1,0.5,1)_both] motion-safe:data-[state=closed]:animate-[sprout-sheet-out_220ms_cubic-bezier(0.4,0,1,1)_both]"

/** A phone page pushed over the one it came from (iOS `navigationDestination`): in from the right and out again. */
export const pageContentMotion =
  "data-[state=closed]:pointer-events-none motion-safe:data-[state=open]:animate-[sprout-push-in_320ms_cubic-bezier(0.32,0.72,0,1)_both] motion-safe:data-[state=closed]:animate-[sprout-pop-out_260ms_cubic-bezier(0.32,0.72,0,1)_both]"

/**
 * Most dialogs are mounted only while open (`{x && <Dialog open …>}`), so Radix never sees them close and cannot
 * play the exit. When an open card or scrim is removed, a lifeless copy takes its place with `data-state="closed"`,
 * runs the same exit keyframes and removes itself. Nothing is copied when the part has no exit animation.
 */
function playExit(node: HTMLElement | null, place: HTMLElement = document.body) {
  if (!node?.isConnected || node.dataset.state !== "open") return
  // Where the part is right now: a pop-up closed before its entrance finished leaves from there, instead of
  // jumping back to full strength first (the flash of a scrim that was still fading in).
  const style = getComputedStyle(node)
  const entrance = style.animationName
  const current = { opacity: style.opacity, transform: style.transform, scale: style.scale, translate: style.translate }
  const copy = node.cloneNode(true) as HTMLElement
  const fields = node.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>("input, textarea")
  copy.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>("input, textarea").forEach((field, index) => {
    if (fields[index]) field.value = fields[index].value
  })
  // A clone starts out scrolled to the top and with empty canvases.
  const canvases = node.querySelectorAll("canvas")
  copy.querySelectorAll("canvas").forEach((canvas, index) => {
    if (canvases[index]?.width && canvases[index].height) canvas.getContext("2d")?.drawImage(canvases[index], 0, 0)
  })
  const parts = [node, ...node.querySelectorAll("*")]
  const scrolled = parts.flatMap((part, index) => part.scrollTop || part.scrollLeft ? [{ index, top: part.scrollTop, left: part.scrollLeft }] : [])
  for (const part of [copy, ...copy.querySelectorAll("[id], [data-testid]")]) { part.removeAttribute("id"); part.removeAttribute("data-testid") }
  copy.setAttribute("aria-hidden", "true")
  copy.inert = true
  copy.style.pointerEvents = "none"
  copy.dataset.state = "closed"
  copy.dataset.dialogExit = ""
  place.append(copy)
  if (scrolled.length) {
    const copies = [copy, ...copy.querySelectorAll("*")]
    for (const { index, top, left } of scrolled) copies[index]?.scrollTo({ top, left, behavior: "instant" })
  }
  const remove = () => copy.remove()
  // No exit of its own: either none, or an entrance not tied to the open state, which would only play again.
  const exit = getComputedStyle(copy).animationName
  if (exit === "none" || exit === entrance) return remove()
  copy.style.opacity = current.opacity
  copy.style.transform = current.transform
  copy.style.scale = current.scale
  copy.style.translate = current.translate
  copy.addEventListener("animationend", (event) => { if (event.target === copy) remove() })
  window.setTimeout(remove, 1500)
  // React StrictMode only pretends to unmount: the real part is still on screen, so drop the copy.
  queueMicrotask(() => { if (node.isConnected) remove() })
}

function assignRef<T>(ref: React.Ref<T> | undefined, node: T | null) {
  if (typeof ref === "function") ref(node)
  else if (ref) (ref as React.RefObject<T | null>).current = node
}

function Dialog({
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Root>) {
  return <DialogPrimitive.Root data-slot="dialog" {...props} />
}

function DialogTrigger({
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Trigger>) {
  return <DialogPrimitive.Trigger data-slot="dialog-trigger" {...props} />
}

function DialogPortal({
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Portal>) {
  return <DialogPrimitive.Portal data-slot="dialog-portal" {...props} />
}

function DialogClose({
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Close>) {
  return <DialogPrimitive.Close data-slot="dialog-close" {...props} />
}

function DialogOverlay({
  className,
  motion = true,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Overlay> & { motion?: boolean }) {
  return (
    <DialogPrimitive.Overlay
      data-slot="dialog-overlay"
      className={cn(
        "fixed inset-0 z-50 bg-stone-950/30 dark:bg-black/60",
        motion && dialogOverlayMotion,
        className
      )}
      {...props}
    />
  )
}

function DialogContent({
  className,
  children,
  overlayProps,
  showCloseButton = true,
  motion = true,
  pane,
  ref,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Content> & {
  overlayProps?: React.ComponentProps<typeof DialogPrimitive.Overlay>
  showCloseButton?: boolean
  /** false only for full-screen surfaces and sheets that bring their own slide (or none). */
  motion?: boolean
  /** The part of the window the dialog covers; its `Dialog` is then not modal. Read once, when the dialog opens. */
  pane?: HTMLElement | null
}) {
  const place = React.useRef(pane ?? undefined)
  const overlayNode = React.useRef<HTMLDivElement | null>(null)
  const contentNode = React.useRef<HTMLDivElement | null>(null)
  React.useLayoutEffect(() => () => {
    playExit(overlayNode.current, place.current)
    playExit(contentNode.current, place.current)
  }, [])
  const overlayRef = overlayProps?.ref
  return (
    <DialogPortal container={place.current}>
      {place.current ? <DialogPrimitive.Close asChild>
        <div ref={overlayNode} data-slot="dialog-overlay" data-state="open" aria-hidden="true"
          className={cn("absolute inset-0 z-40", dialogOverlayMotion, overlayProps?.className)} />
      </DialogPrimitive.Close> : <DialogOverlay motion={motion} {...overlayProps}
        ref={(node: HTMLDivElement | null) => { overlayNode.current = node; assignRef(overlayRef, node) }} />}
      <DialogPrimitive.Content
        ref={(node: HTMLDivElement | null) => { contentNode.current = node; assignRef(ref, node) }}
        data-slot="dialog-content"
        className={cn(
          "fixed top-1/2 left-1/2 z-50 grid w-11/12 max-w-sm -translate-x-1/2 -translate-y-1/2 gap-4 rounded-xl bg-white p-5 text-sm text-stone-900 shadow-xl ring-1 ring-stone-950/10 outline-none dark:bg-[#262626] dark:text-[#f4f4f4] dark:ring-white/12",
          motion && dialogContentMotion,
          className,
          place.current && "absolute inset-x-6 inset-y-[72px] m-auto h-fit max-h-[calc(100%-144px)] w-auto translate-x-0 translate-y-0"
        )}
        {...props}
      >
        <CanvasCover content={contentNode} overlay={overlayNode} />
        {children}
        {showCloseButton && (
          <DialogPrimitive.Close data-slot="dialog-close" asChild>
            <Button
              variant="ghost"
              className="absolute top-2 right-2"
              size="icon-sm"
            >
              <Glyph name="close" size={20} />
              <span className="sr-only">关闭</span>
            </Button>
          </DialogPrimitive.Close>
        )}
        {motion && <SteadySize />}
      </DialogPrimitive.Content>
    </DialogPortal>
  )
}

/** On phones the status bar follows the dialog: dimmed with the page, or the dialog's own colour when it fills the screen. */
function CanvasCover({ content, overlay }: {
  content: React.RefObject<HTMLDivElement | null>
  overlay: React.RefObject<HTMLDivElement | null>
}) {
  React.useEffect(() => {
    return content.current ? coverForDialog(content.current, overlay.current) : undefined
  }, [content, overlay])
  return null
}

/** Finds the card as its parent: the card's own ref is only set after the first layout pass of what is in it. */
function SteadySize() {
  const mark = React.useRef<HTMLSpanElement>(null)
  React.useLayoutEffect(() => mark.current?.parentElement ? steadySize(mark.current.parentElement) : undefined, [])
  return <span ref={mark} hidden />
}

function DialogHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="dialog-header"
      className={cn("flex flex-col gap-2", className)}
      {...props}
    />
  )
}

function DialogFooter({
  className,
  showCloseButton = false,
  children,
  ...props
}: React.ComponentProps<"div"> & {
  showCloseButton?: boolean
}) {
  return (
    <div
      data-slot="dialog-footer"
      className={cn(
        "-mx-5 -mb-5 flex flex-col-reverse gap-2 rounded-b-xl border-t border-stone-200 bg-stone-50 p-4 sm:flex-row sm:justify-end dark:border-[#484848] dark:bg-[#2c2c2e]",
        className
      )}
      {...props}
    >
      {children}
      {showCloseButton && (
        <DialogPrimitive.Close asChild>
          <Button variant="outline">关闭</Button>
        </DialogPrimitive.Close>
      )}
    </div>
  )
}

function DialogTitle({
  className,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Title>) {
  return (
    <DialogPrimitive.Title
      data-slot="dialog-title"
      className={cn(
        "pr-8 text-base leading-none font-semibold",
        className
      )}
      {...props}
    />
  )
}

function DialogDescription({
  className,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Description>) {
  return (
    <DialogPrimitive.Description
      data-slot="dialog-description"
      className={cn(
        "text-sm text-stone-600 dark:text-[#adadad]",
        className
      )}
      {...props}
    />
  )
}

export {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogOverlay,
  DialogPortal,
  DialogTitle,
  DialogTrigger,
}
