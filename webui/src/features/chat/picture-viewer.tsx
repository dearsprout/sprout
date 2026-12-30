import { ArrowUp, Check, ChevronLeft, Plus, SmilePlus, Trash2 } from "@/components/ui/icons";
import { DropdownMenu } from "radix-ui";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { api } from "@/client/api";
import type { Artifact, ImagePoint } from "@/client/api";
import { errorMessage } from "@/client/format";
import { AlertCard } from "@/components/ui/alert-card";
import { Glyph } from "@/components/ui/glyph";
import { ImageHero } from "@/components/ui/image-hero";
import { pressMenuDestructive, pressMenuPanel, pressMenuRow } from "@/components/ui/press-menu";
import { useToast } from "@/components/ui/toast";
import { canDownload, downloadFile, shareFile } from "@/lib/download-file";
import { copyImage } from "@/features/library/media-actions";
import { addPictureSticker } from "@/features/stickers/stickers";
import { cn } from "@/lib/utils";
import { ComposerAttachmentTray } from "./composer-attachment-tray";
import { useComposerAttachments } from "./composer-attachments";
import { clock, frameIndex, frameTime, FrameStrip, toggleVideo, useVideoFrames, VideoControls } from "./video-stage";
import type { ComposerAttachment } from "./composer-attachments";

export type PictureReply = { text: string; points?: ImagePoint[]; times?: number[]; media?: ComposerAttachment[] };
/** A comment belongs to a spot of a picture or to a moment of a video. */
type Comment = Partial<ImagePoint> & { id: number; text: string; time?: number };

const maxComments = 20;
/** Stands for a picture that has no thumbnail. */
const blank = ({ width, height }: Artifact) => "data:image/svg+xml," + encodeURIComponent(
  `<svg xmlns="http://www.w3.org/2000/svg" width="${width && height ? width : 300}" height="${width && height ? height : 400}"><rect width="100%" height="100%" fill="#1f1f1f"/></svg>`);
const isVideo = (item: Artifact) => item.mediaType === "video/mp4";
const glass = "border border-white/14 bg-[#1c1c1e]/90 text-white backdrop-blur-lg";
const round = cn(glass, "grid size-11 shrink-0 place-items-center rounded-full");
const blueRound = "grid size-9 shrink-0 place-items-center rounded-full bg-[#3b8df5] text-white disabled:bg-white/14 disabled:text-white/45";

/** Comments as the numbered lines the message shows; line n belongs to point or moment n. */
export function pictureReplyText(comments: readonly { text: string; time?: number }[], prompt: string) {
  return [comments.map((comment, index) => `${index + 1}. ${comment.time === undefined ? "" : `${clock(comment.time)} • `}${comment.text.trim()}`).join("\n"), prompt.trim()].filter(Boolean).join("\n\n");
}

/** How far the keyboard reaches up from the bottom edge, and how far the browser moved the page to show the field. */
function useKeyboard() {
  const [keyboard, setKeyboard] = useState({ height: 0, shift: 0 });
  useEffect(() => {
    const view = window.visualViewport;
    if (!view) return;
    const read = () => {
      const hidden = view.scale === 1 ? Math.round(document.documentElement.clientHeight - view.height - view.offsetTop) : 0;
      setKeyboard(hidden > 80 ? { height: hidden, shift: Math.round(view.offsetTop) } : { height: 0, shift: 0 });
    };
    read();
    view.addEventListener("resize", read);
    view.addEventListener("scroll", read);
    return () => { view.removeEventListener("resize", read); view.removeEventListener("scroll", read); };
  }, []);
  return keyboard;
}

/**
 * The pictures and videos of the conversation on phones: the opened one grows out of its message onto black, with
 * a field to say what should change, and a sideways swipe turns to the ones before and after it. The pencil button opens
 * the comments: each tap on a picture places a numbered point with its own text; on a video each belongs to a chosen
 * frame. What is sent answers the message the shown one came with.
 */
export function PictureViewer({ item: opened, items, sessionID, card, canReply, reply, removed, onClosed }: {
  item: Artifact; items: Artifact[]; sessionID: string; card: (id: string) => HTMLElement | null | undefined; canReply: boolean;
  reply: (item: Artifact, reply: PictureReply) => void; removed: () => void; onClosed: () => void;
}) {
  // Messages that arrive meanwhile do not move the pictures.
  const [pages] = useState(() => items.some(({ id }) => id === opened.id) ? items : [opened]);
  const [index, setIndex] = useState(() => pages.findIndex(({ id }) => id === opened.id));
  const item = pages[index];
  const video = isVideo(item);
  const url = api.artifactURL(sessionID, item.id);
  const poster = (page?: Artifact) => page && (isVideo(page) && !page.hasThumbnail ? blank(page) : api.artifactURL(sessionID, page.id, true));
  const [source, setSource] = useState(() => card(opened.id));
  const player = useRef<HTMLVideoElement>(null);
  const [muted, setMuted] = useState(true);
  const [size, setSize] = useState<{ id: string; width: number; height: number }>();
  const [broken, setBroken] = useState<string>();
  const [frame, setFrame] = useState(0);
  const [mode, setMode] = useState<"view" | "prompt" | "comment">("view");
  const [prompt, setPrompt] = useState("");
  const [comments, setComments] = useState<Comment[]>([]);
  /** The comment being written; it keeps its place among the others. */
  const [editing, setEditing] = useState<number>();
  const [asking, setAsking] = useState<"discard" | "delete">();
  const [menu, setMenu] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const toast = useToast();
  const tray = useComposerAttachments(canReply, toast.show);
  const keyboard = useKeyboard();
  const field = useRef<HTMLTextAreaElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const top = useRef<HTMLDivElement>(null);
  const bottom = useRef<HTMLDivElement>(null);
  const nextID = useRef(0);
  const outbox = useRef<PictureReply>(undefined);
  const [stage, setStage] = useState({ top: 143, bottom: canReply ? 144 : 63, side: 32 });

  const current = comments.find((comment) => comment.id === editing);
  const saved = comments.filter((comment) => comment.id !== editing && comment.text.trim());
  const value = current ? current.text : prompt;
  const wholeText = pictureReplyText(saved, prompt);
  const canSend = Boolean(wholeText) && tray.ready;
  const frames = useVideoFrames(url, video && mode === "comment");

  // Comments are written over a still picture; playback goes on after them.
  const commenting = video && mode === "comment";
  const wasCommenting = useRef(false);
  useEffect(() => {
    const node = player.current;
    if (!node || commenting === wasCommenting.current) return;
    wasCommenting.current = commenting;
    if (commenting) {
      node.pause();
      showFrame(frameIndex(node.currentTime, node.duration));
    } else void node.play().catch(() => undefined);
  });

  function showFrame(index: number) {
    const node = player.current;
    setFrame(index);
    if (!node?.duration) return;
    const time = frameTime(index, node.duration);
    node.currentTime = time;
    setComments((before) => before.map((comment) => comment.id === editing ? { ...comment, time } : comment));
  }

  function commentOnFrame() {
    const node = player.current;
    if (!node?.duration || comments.length >= maxComments) {
      if (node?.duration) toast.show(`最多添加 ${maxComments} 条评论`);
      field.current?.blur();
      return;
    }
    const id = ++nextID.current;
    setComments((before) => [...before, { id, time: frameTime(frame, node.duration), text: "" }]);
    setEditing(id);
  }

  function edit(id: number) {
    // The tap that placed a point also ends on it.
    if (id !== editing) {
      finishComment();
      setEditing(id);
    }
    const time = comments.find((comment) => comment.id === id)?.time;
    if (time !== undefined && player.current) {
      setFrame(frameIndex(time, player.current.duration));
      player.current.currentTime = time;
    }
    field.current?.focus({ preventScroll: true });
  }

  // The picture takes what the bar above and the field below leave free.
  useLayoutEffect(() => {
    const measure = () => {
      const root = top.current?.offsetParent;
      if (!top.current || !root) return;
      const roomy = mode === "view";
      const free = bottom.current ? root.clientHeight - bottom.current.offsetTop : 13;
      const next = { top: top.current.offsetTop + top.current.offsetHeight + (roomy ? 30 : 22), bottom: free + (roomy ? 40 : 13), side: roomy ? 32 : 16 };
      setStage((before) => before.top === next.top && before.bottom === next.bottom && before.side === next.side ? before : next);
    };
    measure();
    const observer = new ResizeObserver(measure);
    if (bottom.current) observer.observe(bottom.current);
    window.addEventListener("resize", measure);
    return () => { observer.disconnect(); window.removeEventListener("resize", measure); };
  }, [mode, keyboard]);

  useLayoutEffect(() => {
    const node = field.current;
    if (!node) return;
    node.style.height = "0px";
    node.style.height = `${Math.min(node.scrollHeight, 110)}px`;
  }, [value, mode, editing]);

  function write(text: string) {
    if (current) setComments((before) => before.map((comment) => comment.id === current.id ? { ...comment, text } : comment));
    else setPrompt(text);
  }

  /** Leaves the comment being written: one without text goes with its point. */
  function finishComment() {
    setComments((before) => before.filter((comment) => comment.text.trim()));
    setEditing(undefined);
  }

  function dropComment() {
    setComments((before) => before.filter((comment) => comment.id !== editing));
    setEditing(undefined);
    field.current?.blur();
  }

  function place(point: ImagePoint) {
    if (current && !current.text.trim()) {
      setComments((before) => before.map((comment) => comment.id === current.id ? { ...comment, ...point } : comment));
    } else if (comments.length >= maxComments) {
      toast.show(`最多添加 ${maxComments} 条评论`);
      return;
    } else {
      const id = ++nextID.current;
      setComments((before) => [...before, { id, ...point, text: "" }]);
      setEditing(id);
    }
    // Still inside the tap, which is when the keyboard may open.
    field.current?.focus({ preventScroll: true });
  }

  function back() {
    if (commenting && comments.some((comment) => comment.text.trim())) {
      // The comments wait in the field's card; the pencil button goes back to them.
      finishComment();
      field.current?.blur();
      setMode("prompt");
      return;
    }
    if (comments.some((comment) => comment.text.trim())) {
      field.current?.blur();
      setAsking("discard");
      return;
    }
    leave();
  }

  function leave() {
    setComments([]);
    setEditing(undefined);
    setMode("view");
    field.current?.blur();
  }

  /** Read when the menu opens: the share sheet only opens shortly after the tap. */
  const file = useRef<{ url: string; blob: Promise<Blob> }>(undefined);
  const content = () => {
    if (file.current?.url !== url) {
      const blob = fetch(url).then((response) => {
        if (!response.ok) throw new Error(video ? "无法读取视频。" : "无法读取图片。");
        return response.blob();
      });
      file.current = { url, blob };
      blob.catch(() => { if (file.current?.blob === blob) file.current = undefined; });
    }
    return file.current.blob;
  };
  const fail = (problem: unknown) => toast.show(errorMessage(problem));
  const copy = () => void copyImage(content()).then(() => toast.show("已复制到剪贴板"), fail);
  const share = () => void content().then((blob) => shareFile(blob, item.name)).catch(fail);
  const save = () => void content().then((blob) => downloadFile(blob, item.name)).catch(fail);

  const bar = (close: () => void) => <div ref={top} data-hero-chrome="" className="absolute inset-x-5 flex h-11 items-center gap-3 text-white"
    style={{ top: `calc(var(--bar-inset) + ${keyboard.shift}px)` }}>
    {mode === "view" ? <>
      <button type="button" aria-label="关闭" className={round} onClick={close}><Glyph name="close" size={24} /></button>
      <span className="flex-1" />
      {/* The menu covers its button, so it opens on the click: opened by the press, it would take the release as a choice. */}
      <DropdownMenu.Root modal={false} open={menu} onOpenChange={setMenu}>
        <DropdownMenu.Trigger asChild><button type="button" aria-label={video ? "视频操作" : "图片操作"} className={round} onPointerDown={(event) => event.preventDefault()} onClick={() => { void content().catch(() => undefined); setMenu(true); }}><Glyph name="more" size={24} /></button></DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content data-theme="dark" align="end" sideOffset={-44} collisionPadding={12} aria-label={video ? "视频操作" : "图片操作"}
            className={cn(pressMenuPanel, "z-[90] w-[250px] origin-(--radix-dropdown-menu-content-transform-origin) rounded-[30px] p-2.5 text-[17px] motion-safe:animate-[sprout-menu-in_240ms_cubic-bezier(0.2,1.1,0.3,1)_both]")}>
            <DropdownMenu.Item className={pressMenuRow} onSelect={share}><Glyph name="share" size={22} />分享</DropdownMenu.Item>
            {!video && <DropdownMenu.Item className={pressMenuRow} onSelect={copy}><Glyph name="copy" size={22} />复制</DropdownMenu.Item>}
            {canDownload() && <DropdownMenu.Item className={pressMenuRow} onSelect={save}><Glyph name="download" size={22} />保存</DropdownMenu.Item>}
            {!video && <DropdownMenu.Item className={pressMenuRow} onSelect={() => void addPictureSticker(sessionID, item.id).then(() => toast.show("已添加到表情包"), fail)}><SmilePlus aria-hidden="true" className="size-[22px]" strokeWidth={1.7} />添加为表情包</DropdownMenu.Item>}
            <DropdownMenu.Separator className="mx-3 my-1.5 h-px bg-[#3a3a3a]" />
            <DropdownMenu.Item className={cn(pressMenuRow, pressMenuDestructive)} onSelect={() => { setFailure(""); setAsking("delete"); }}><Glyph name="trash" size={22} />删除</DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
    </> : <>
      <button type="button" aria-label="返回" className={round} onClick={back}><ChevronLeft aria-hidden="true" className="size-6" /></button>
      <div className="min-w-0">
        <p className="text-[17px] leading-[22px] font-semibold">{mode === "comment" ? "评论" : "提示"}</p>
        {mode === "comment" && <p className="text-[13px] leading-[17px] text-white/60">{video ? "选一帧添加评论" : "轻触以添加点位评论"}</p>}
      </div>
    </>}
  </div>;

  const send = (close: () => void) => {
    if (!canSend) return;
    outbox.current = { text: wholeText, points: saved.length && !video ? saved.map(({ x = 0, y = 0 }) => ({ x, y })) : undefined,
      times: saved.length && video ? saved.map(({ time = 0 }) => Math.floor(time * 10) / 10) : undefined, media: tray.take() };
    field.current?.blur();
    close();
  };

  const composer = (close: () => void) => {
    const pinned = mode !== "view" && !current && saved.length > 0;
    const written = Boolean(value.trim());
    return <div ref={bottom} data-hero-chrome="" className="absolute inset-x-4 text-white"
      style={{ bottom: keyboard.height ? keyboard.height + 8 : "max(16px, calc(env(safe-area-inset-bottom) + 14px))" }}>
      {/* The keyboard needs the room while a comment is written. */}
      {commenting && !keyboard.height && <FrameStrip frames={frames} selected={frame} select={showFrame} edit={edit}
        marks={comments.map(({ id, time = 0, text }) => ({ id, text, frame: frameIndex(time, player.current?.duration ?? 0) }))} />}
      <form aria-label={`${video ? "视频" : "图片"}${mode === "comment" ? "评论" : "提示"}`} className="flex items-end gap-2"
      onSubmit={(event) => {
        event.preventDefault();
        if (!current) send(close);
        else if (written) { finishComment(); field.current?.blur(); }
      }}>
      <div className={cn(glass, "flex min-w-0 flex-1 flex-col rounded-[22px]", pinned && "rounded-[24px]")}>
        {pinned && <div className="flex items-center justify-between ps-[18px] pe-1.5 pt-1">
          <p className="text-[15px] leading-5 font-medium">{saved.length} 条评论</p>
          <button type="button" aria-label="移除全部评论" className="grid size-10 place-items-center text-white/70" onClick={() => setAsking("discard")}><Glyph name="close" size={18} /></button>
        </div>}
        {tray.items.length > 0 && <div className="px-2 pt-1"><ComposerAttachmentTray items={tray.items} retry={tray.retry} remove={tray.remove} /></div>}
        <div className="flex min-h-[42px] items-end">
          <button type="button" aria-label="添加图片" disabled={!tray.canAddImage || !tray.slots} className="grid h-[42px] w-11 shrink-0 place-items-center disabled:opacity-40"
            onClick={() => picker.current?.click()}><Plus aria-hidden="true" className="size-[22px]" strokeWidth={2} /></button>
          <textarea ref={field} rows={1} value={value} maxLength={4000} enterKeyHint={current ? "done" : "send"} placeholder="想怎么改？"
            aria-label={current ? `第 ${comments.indexOf(current) + 1} 条评论` : "修改要求"}
            className="min-w-0 flex-1 resize-none self-center bg-transparent text-[17px] leading-[22px] outline-none placeholder:text-white/45"
            onFocus={() => { if (mode === "view") setMode("prompt"); else if (commenting && !current) commentOnFrame(); }}
            onChange={(event) => write(event.target.value)}
            onKeyDown={(event) => {
              if (event.key !== "Enter" || event.shiftKey || event.nativeEvent.isComposing) return;
              event.preventDefault();
              event.currentTarget.form?.requestSubmit();
            }} />
          {current ? written && <button type="submit" aria-label="完成评论" className={cn(blueRound, "m-[3px]")}><Check aria-hidden="true" className="size-5" strokeWidth={2.4} /></button>
            : (mode !== "view" || canSend) && (pinned || written) && <button type="submit" aria-label="发送" disabled={!canSend} className={cn(blueRound, "m-[3px]")}><ArrowUp aria-hidden="true" className="size-5" strokeWidth={2.4} /></button>}
        </div>
      </div>
      {current ? <button type="button" aria-label={written ? "删除评论" : "取消评论"} className={round} onClick={dropComment}>
        {written ? <Trash2 aria-hidden="true" className="size-[21px]" strokeWidth={1.8} /> : <Glyph name="close" size={22} />}
      </button> : mode !== "comment" && <button type="button" aria-label={video ? "评论关键帧" : "添加点位评论"} className={round} onClick={() => { field.current?.blur(); setMode("comment"); }}>
        <CommentMark />
      </button>}
      <input ref={picker} type="file" accept="image/*" multiple hidden onChange={(event) => {
        tray.add([...event.target.files ?? []], false);
        event.target.value = "";
      }} />
      </form>
    </div>;
  };

  const pins: ReactNode = comments.map((comment, index) => comment.x !== undefined && comment.y !== undefined && <button key={comment.id} type="button" aria-label={`第 ${index + 1} 条评论${comment.text.trim() ? `：${comment.text.trim()}` : ""}`}
    aria-current={comment.id === editing || undefined} onClick={() => edit(comment.id)}
    style={{ left: `${comment.x * 100}%`, top: `${comment.y * 100}%` }}
    className="absolute grid size-11 -translate-1/2 place-items-center">
    <span className={cn("grid size-6 place-items-center rounded-full border-2 border-white text-[13px] leading-none font-semibold text-white shadow-[0_1px_4px_#00000066] motion-safe:animate-[sprout-menu-in_180ms_ease-out_both]",
      comment.id === editing ? "bg-[#3b8df5]" : "bg-black")}>{index + 1}</span>
  </button>);

  return <>
    <ImageHero src={video ? poster(item)! : url} thumbnail={poster(item)} label={item.name} source={source}
      media={video && <video key={item.id} ref={player} src={url} muted={muted} autoPlay loop playsInline aria-label={item.name}
        className="pointer-events-none absolute inset-0 size-full rounded-[inherit] object-cover"
        onLoadedMetadata={({ currentTarget }) => setSize({ id: item.id, width: currentTarget.videoWidth, height: currentTarget.videoHeight })}
        onError={() => setBroken(item.id)} />}
      size={size?.id === item.id ? size : undefined} centreTap={video && mode === "view" && broken !== item.id ? () => toggleVideo(player.current) : undefined}
      neighbours={{ previous: poster(pages[index - 1]), next: poster(pages[index + 1]) }}
      onPage={(step) => { setIndex(index + step); setSource(card(pages[index + step].id)); setFrame(0); }}
      sourceCorner={source ? parseFloat(getComputedStyle(source).borderRadius) || 12 : 12} stage={stage} locked={mode !== "view"}
      tap={mode === "view" ? undefined : (point) => {
        if (commenting) { finishComment(); field.current?.blur(); }
        else if (mode === "comment" && point) place(point);
        else if (mode === "prompt") back();
      }}
      escape={mode === "view" ? undefined : back}
      overlay={!video ? pins : broken === item.id
        ? <p role="alert" className="absolute inset-x-4 top-1/2 -translate-y-1/2 text-center text-[15px] leading-5 text-white">此浏览器无法播放这个视频，可以{canDownload() ? "保存" : "分享到其他应用"}后查看。</p>
        : mode !== "comment" && <VideoControls key={item.id} video={player} muted={muted} setMuted={setMuted} whole={mode === "view"} />} chrome={(close) => <>{bar(close)}{canReply && composer(close)}</>}
      onClosed={() => {
        onClosed();
        if (outbox.current) reply(item, outbox.current);
      }} />
    {asking === "discard" && <AlertCard title="放弃评论？" message="你的评论将被移除。" action={{ label: "放弃", danger: true }} close={() => setAsking(undefined)}
      submit={() => { setAsking(undefined); leave(); }} />}
    {asking === "delete" && <AlertCard title="删除文件？" message={failure || "这个文件将永久删除。"} locked={busy} action={{ label: "删除", danger: true }} close={() => setAsking(undefined)}
      submit={() => {
        setBusy(true);
        void api.deleteArtifact(sessionID, item.id).then(() => { onClosed(); removed(); }, (problem: unknown) => {
          setFailure(errorMessage(problem));
          setBusy(false);
        });
      }} />}
    {toast.view}
  </>;
}

/** A pencil in a speech bubble. */
function CommentMark() {
  return <span aria-hidden="true" className="relative grid size-6 place-items-center">
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" className="size-6">
      <path d="M12.5 4H12a8 8 0 0 0-6.9 12L4 20l4-1.1A8 8 0 0 0 20 12v-.5" />
      <path d="M18.3 3.7a1.7 1.7 0 0 1 2.4 2.4L13 13.8l-3.2.8.8-3.2z" />
    </svg>
  </span>;
}
