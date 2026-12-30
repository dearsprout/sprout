import { Camera, CirclePlay, Image, Paperclip } from "@/components/ui/icons";
import { useRef } from "react";
import type { ChangeEvent } from "react";
import { AppActionSheet } from "@/features/apps/app-action-sheet";
import type { SheetAction } from "@/features/apps/app-action-sheet";
import { readTextFile } from "./text-file";

const rowIcon = { "aria-hidden": true, className: "size-[21px]", strokeWidth: 1.7 } as const;

/**
 * The composer's 「+」 on phones (iOS `AddPanel`): 相机, 添加照片, 添加视频 and 添加文件. A page
 * cannot show the newest photos as the app does. Kinds the service does not accept are left out. Pictures and videos go to the composer's tray; a
 * text file joins the draft.
 */
export function AddPanel({ open, onOpenChange, images, videos, slots, addMedia, addText, notify }: {
  open: boolean; onOpenChange: (open: boolean) => void;
  images: boolean; videos: boolean;
  /** How many more attachments the tray takes. */
  slots: number;
  addMedia: (files: File[], video: boolean) => void;
  addText: (text: string) => void;
  notify: (message: string) => void;
}) {
  const camera = useRef<HTMLInputElement>(null);
  const photos = useRef<HTMLInputElement>(null);
  const video = useRef<HTMLInputElement>(null);
  const file = useRef<HTMLInputElement>(null);

  function chosen(event: ChangeEvent<HTMLInputElement>) {
    const selection = [...event.currentTarget.files ?? []];
    event.currentTarget.value = "";
    return selection;
  }

  async function attachText(selection?: File) {
    if (!selection) return;
    try {
      addText(await readTextFile(selection));
    } catch {
      notify("请选择小于 24 KB 的 UTF-8 文本文件。");
    }
  }

  const full = slots === 0;
  const media = { disabled: full, immediate: true } as const;
  const actions: SheetAction[] = [
    ...images ? [
      { id: "camera", title: "相机", icon: <Camera {...rowIcon} />, ...media, run: () => camera.current?.click() },
      { id: "photo", title: "添加照片", icon: <Image {...rowIcon} />, ...media, run: () => photos.current?.click() },
    ] : [],
    ...videos ? [{ id: "video", title: "添加视频", icon: <CirclePlay {...rowIcon} />, ...media, run: () => video.current?.click() }] : [],
    { id: "file", title: "添加文件", icon: <Paperclip {...rowIcon} />, immediate: true, run: () => file.current?.click() },
  ];

  const hidden = { type: "file", "aria-hidden": true, tabIndex: -1, className: "hidden" } as const;
  // Asking for JPEG and PNG makes iOS hand over HEIC photos as JPEG.
  const pictures = "image/jpeg,image/png,image/webp,image/gif";
  return <>
    <AppActionSheet open={open} onOpenChange={onOpenChange} title="添加内容" description="选择要添加到聊天的内容" actions={actions} />
    <input {...hidden} ref={camera} accept="image/jpeg,image/png" capture="environment" onChange={(event) => addMedia(chosen(event), false)} />
    <input {...hidden} ref={photos} accept={pictures} multiple={slots > 1} onChange={(event) => addMedia(chosen(event), false)} />
    <input {...hidden} ref={video} accept="video/mp4,.mp4" onChange={(event) => addMedia(chosen(event), true)} />
    <input {...hidden} ref={file} accept="text/*,application/json,.txt,.md,.csv,.json,.log" onChange={(event) => void attachText(chosen(event)[0])} />
  </>;
}
