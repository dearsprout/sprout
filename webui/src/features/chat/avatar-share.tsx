import { useEffect, useState } from "react";
import type { MouseEvent } from "react";
import { api } from "@/client/api";
import type { AvatarClip, AvatarMotionState, CardOf } from "@/client/api";
import { errorMessage } from "@/client/format";
import { DetentSheet } from "@/components/ui/detent-sheet";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { Glyph } from "@/components/ui/glyph";
import { KeptPicture } from "@/components/ui/kept-picture";
import { useToast } from "@/components/ui/toast";
import { LoopingAvatarVideo } from "@/features/identity/portrait";
import { canDownload, downloadFile, shareFile } from "@/lib/download-file";
import { copyImage } from "@/features/library/media-actions";
import { cn } from "@/lib/utils";

const focus = "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400";
const plates = ["linear-gradient(160deg,#ffe3ec,#ffc6d6)", "linear-gradient(160deg,#ffe9d6,#ffd0ac)"];

const stateNames: Record<AvatarMotionState, string> = { idle: "待机", working: "工作中", making_something: "创作中", waking: "唤醒", milestone_level_up: "庆祝" };

interface SharePicture { still: string; video?: string; name: string }

/** A new avatar in the conversation: the picture without a frame, then a card that offers to share it. */
export function AvatarShareCard({ reference, sessionID, mobile, radius, fill, working, revision, open, keepComposerFocus }: {
  reference: CardOf<"avatar_share">; sessionID: string; mobile: boolean; radius: string; fill?: string;
  /** The working picture of this avatar, while it is the one in use. */
  working?: string;
  /** Moves on while the animations of the avatar in use are still being made. */
  revision?: number;
  open: (id: string) => void; keepComposerFocus: (event: MouseEvent) => void;
}) {
  const [sharing, setSharing] = useState(false);
  const [clips, setClips] = useState<AvatarClip[]>([]);
  const picture = reference.artifactId;
  useEffect(() => {
    const controller = new AbortController();
    api.avatarMotion(reference.id, controller.signal).then(({ states }) => setClips(states), () => undefined);
    return () => controller.abort();
  }, [reference.id, revision]);
  const idle = clips.find(({ state }) => state === "idle");
  // The avatar may have been drawn in another conversation; its picture is shown here but opens only there.
  const owner = reference.sessionId ?? sessionID;
  return <li className="flex w-[340px] max-w-full flex-col items-start gap-2">
    {picture && <button type="button" disabled={owner !== sessionID} aria-label="查看新头像" data-attachment={picture} data-keep-composer-focused onMouseDown={keepComposerFocus}
      onClick={() => open(picture)} className={cn("relative block size-[218px] max-w-full overflow-hidden rounded-[20px]", focus)}>
      <KeptPicture src={api.artifactURL(owner, picture, true)} className="size-full" />
      {idle && <LoopingAvatarVideo src={idle.video} className="absolute inset-0 size-full" />}
    </button>}
    <div style={{ backgroundColor: fill, borderRadius: radius }} className="flex w-full flex-col p-[15px]">
      <p className="font-semibold">{reference.title}</p>
      {reference.summary && <p className="mt-0.5">{reference.summary}</p>}
      {picture && <button type="button" data-keep-composer-focused onMouseDown={keepComposerFocus} onClick={() => setSharing(true)}
        className={cn("mt-3 min-h-11 w-full rounded-full bg-white text-[16px] font-semibold text-[#101010] dark:bg-white/14 dark:text-[#f4f4f4]", focus)}>分享头像</button>}
    </div>
    {sharing && picture && <AvatarShareSheet mobile={mobile} close={() => setSharing(false)}
      pictures={clips.length ? clips.map(({ state, still, video }) => ({ still, video, name: stateNames[state] }))
        : [{ still: api.artifactURL(owner, picture), name: "新头像" }, ...working ? [{ still: working, name: "工作中" }] : []]} />}
  </li>;
}

function AvatarShareSheet({ pictures, mobile, close }: { pictures: SharePicture[]; mobile: boolean; close: () => void }) {
  const [page, setPage] = useState(0);
  const [busy, setBusy] = useState(false);
  const toast = useToast();
  const title = "分享我的助理形象";

  const current = pictures[Math.min(page, pictures.length - 1)];
  async function load(src: string) {
    const response = await fetch(src);
    if (!response.ok) throw new Error("暂时无法读取头像，请重试。");
    return response.blob();
  }
  async function run(action: () => Promise<void>) {
    setBusy(true);
    try { await action(); } catch (failure) { toast.show(errorMessage(failure)); } finally { setBusy(false); }
  }
  const name = (blob: Blob) => `头像.${blob.type === "video/mp4" ? "mp4" : blob.type === "image/jpeg" ? "jpg" : "png"}`;
  const actions = [
    { label: "分享", icon: "share", run: async () => { const blob = await load(current.video ?? current.still); await shareFile(blob, name(blob)); } },
    { label: "复制", icon: "copy", run: async () => { await copyImage(load(current.still)); toast.show("已复制"); } },
    ...canDownload() ? [{ label: "下载", icon: "download", run: async () => { const blob = await load(current.video ?? current.still); downloadFile(blob, name(blob)); } } as const] : [],
  ] as const;

  const body = <div className="flex h-full min-h-0 flex-col">
    <p aria-hidden="true" className="px-4 pt-[20px] pe-16 text-[22px] leading-7 font-semibold">{title}</p>
    <div role="group" aria-label="头像图片" tabIndex={0} onScroll={(event) => {
      const { scrollLeft, clientWidth } = event.currentTarget;
      if (clientWidth) setPage(Math.min(pictures.length - 1, Math.max(0, Math.round(scrollLeft / clientWidth))));
    }} className="mt-4 flex min-h-0 flex-1 snap-x snap-mandatory overflow-x-auto overscroll-x-contain outline-none [scrollbar-width:none]">
      {pictures.map(({ still, video, name }, index) => <div key={still + name} className="grid h-full w-full shrink-0 snap-center grid-rows-[minmax(0,1fr)] place-items-center px-4">
        <div style={{ backgroundImage: plates[index % plates.length] }} className="grid aspect-[4/5] h-full max-h-[420px] max-w-full place-items-center rounded-[28px]">
          <div className="relative aspect-square w-[70%] overflow-hidden rounded-[24px] shadow-[0_10px_30px_#00000024]">
            <img src={still} alt={name} draggable={false} className="size-full object-cover" />
            {video && index === page && <LoopingAvatarVideo src={video} className="absolute inset-0 size-full" />}
          </div>
        </div>
      </div>)}
    </div>
    {current.video && <p aria-hidden="true" className="mt-3 text-center text-[15px] text-black/55 dark:text-white/60">{current.name}</p>}
    {pictures.length > 1 && <div aria-hidden="true" className="mt-3 flex justify-center gap-1.5">
      {pictures.map(({ still, name }, index) => <span key={still + name} className={cn("size-[7px] rounded-full", index === page ? "bg-current" : "bg-current/20")} />)}
    </div>}
    <ul className="mt-4 flex gap-2 border-t border-black/6 px-4 pt-3 pb-[max(20px,env(safe-area-inset-bottom))] dark:border-white/10">
      {actions.map((action) => <li key={action.label}>
        <button type="button" disabled={busy} className="flex w-[80px] flex-col items-center gap-2 text-[13px] leading-[17px] disabled:opacity-50" onClick={() => void run(action.run)}>
          <span className="grid size-[58px] place-items-center rounded-full bg-black/5 dark:bg-white/10"><Glyph name={action.icon} size={24} /></span>
          {action.label}
        </button>
      </li>)}
    </ul>
    {toast.view}
  </div>;

  if (mobile) return <DetentSheet title={title} description="左右滑动选择一张头像" rest={0.76} grows={false} scrolls={false} close={close} closeLabel="关闭分享">{body}</DetentSheet>;
  return <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
    <DialogContent className="h-[min(640px,86dvh)] max-w-[420px] overflow-hidden rounded-[26px] p-0">
      <DialogTitle className="sr-only">{title}</DialogTitle>
      <DialogDescription className="sr-only">左右滑动选择一张头像</DialogDescription>
      {body}
    </DialogContent>
  </Dialog>;
}
