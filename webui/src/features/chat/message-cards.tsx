import { Check, FileAudio, FileBraces, FileImage, FilePlay, FileText, House, Table } from "@/components/ui/icons";
import { DropdownMenu } from "radix-ui";
import { useRef, useState } from "react";
import type { MouseEvent as ReactMouseEvent } from "react";
import { Failure } from "@/components/ui/feedback";
import type { Artifact, CardOf, Message, MessageCard } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { KeptPicture } from "@/components/ui/kept-picture";
import { canDownload } from "@/lib/download-file";
import { useAppCover } from "@/features/apps/app-cover";
import { AppIcon } from "@/features/apps/app-icon";
import { downloadStaticApp, useAppKind, useAppPin } from "@/features/apps/app-menu";
import { fileSize } from "@/lib/file-size";
import { cn } from "@/lib/utils";
import { ConnectorConnectReference } from "./connector-connect-reference";
import { ModelSetupReference } from "./model-setup-reference";
import type { MessageCorners } from "./message-layout";
import { RecordCard, useTaskSchedule } from "./record-card";
import { QuoteIcon, referenceAction, useAppReferenceIcon } from "./user-references";
import { term } from "@/lib/skin-theme";
import { cardSummary } from "./widget";

export function ReferenceCard({ reference, sessionID, assistant, radius, fill, onOpenApp, onOpen, onOpenConnectorSettings, keepComposerFocus }: {
  reference: MessageCard; sessionID?: string; assistant: string; radius: string; fill?: string; onOpenApp?: (id: string) => void;
  onOpen?: (reference: MessageCard) => void; onOpenConnectorSettings?: (id?: string) => void; keepComposerFocus?: (event: ReactMouseEvent) => void;
}) {
  const schedule = useTaskSchedule(reference, sessionID);
  if (reference.kind === "connector_connect" && onOpenConnectorSettings) {
    return <ConnectorConnectReference reference={reference} radius={radius} fill={fill} assistant={assistant} open={onOpenConnectorSettings} />;
  }
  if (reference.kind === "model_setup") return <ModelSetupReference reference={reference} radius={radius} fill={fill} />;
  const action = referenceAction(reference, onOpen, onOpenApp);
  const detail = reference.kind === "task" ? schedule
    : reference.kind === "goal" && !reference.sessionId ? `原${term.goal}不可查看。`
    : cardSummary(reference) || { goal: term.goal, idea: term.idea, feed_post: term.feed, mail_thread: "邮件", link: "网页", connector_connect: "连接器" }[reference.kind as string];
  return <li data-slot={reference.kind === "goal" ? "goal-history-reference" : undefined}>
    <RecordCard icon={<QuoteIcon reference={reference} sessionID={sessionID} />} picture={(reference.kind === "idea" || reference.kind === "feed_post") && Boolean(reference.iconName)}
      title={reference.title} detail={detail} radius={radius} fill={fill} open={action?.click}
      label={action && (action.label === reference.title ? action.label : `${action.label} ${reference.title}`)}
      keepComposerFocus={reference.kind === "goal" ? keepComposerFocus : undefined} />
  </li>;
}

/**
 * The app card: the app's picture on top, then its icon, name and kind with a … menu; the whole card opens
 * the app. The cover is a server-rendered snapshot of the published page and saved data. An unavailable
 * preview keeps the picture area blank. The icon is the app's 3D icon; the house tile stands in while it loads and
 * when the app has none. The card
 * is as wide as an assistant bubble can be. The 343:228 picture follows the outer corners with a 4 px inset.
 * A 36 pt icon sits beside a 17 pt name over a 15 pt kind line. Menu as iOS
 * `AppMenuItems`: 置顶; a static page app adds 下载.
 */
export function AppCard({ reference, sessionID, open, corners }: { reference: CardOf<"app">; sessionID?: string; open: (card?: HTMLElement) => void; corners: MessageCorners }) {
  const kind = useAppKind(reference.id);
  const pin = useAppPin(reference.id);
  const cover = useAppCover(reference.id, sessionID);
  const [failed, setFailed] = useState(false);
  useAppReferenceIcon(reference, sessionID);
  const menuRow = "flex h-11 cursor-default items-center gap-2.5 rounded-2xl px-3 outline-none data-highlighted:bg-[#eeeef0] dark:data-highlighted:bg-[#2c2c2e]";
  return <li style={{ borderRadius: corners.outer }} className="relative min-w-0 overflow-hidden inset-ring-[0.5px] inset-ring-black/8 bg-[#e8e8ea] text-[#101010] dark:inset-ring-white/10 dark:bg-[#2c2c2e] dark:text-[#f4f4f4]">
    <button type="button" onClick={(event) => open(event.currentTarget.closest("li") ?? undefined)} aria-label={`打开${term.app}：${reference.title}`} data-testid={`app-card-${reference.id}`}
      className="absolute inset-0 rounded-[inherit] focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400" />
    <div aria-hidden="true" data-testid={cover ? undefined : "app-card-blank"} style={{ borderRadius: corners.cover }}
      className="pointer-events-none relative mx-1 mt-1 aspect-[343/228] w-[calc(100%-8px)] overflow-hidden bg-white dark:bg-[#323232]">
      {cover && <KeptPicture src={cover} className="absolute inset-0" />}
    </div>
    <div className="pointer-events-none flex items-center gap-3 py-2 ps-[11px] pe-1.5">
      <AppIcon appID={reference.id} className="size-9" fallback={
        <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center rounded-[9px] bg-linear-to-b from-[#7da187] to-[#5e856b] text-white">
          <House className="size-[19px]" strokeWidth={2} />
        </span>} />
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[17px] leading-[22px] font-medium">{reference.title}</span>
        <span className="block text-[15px] leading-5 text-[#676c6c] dark:text-[#adadad]">{failed ? `无法导出${term.app}` : term.app}</span>
      </span>
      <DropdownMenu.Root modal={false}>
        <DropdownMenu.Trigger asChild>
          <button type="button" aria-label={`${term.app}操作`} className="pointer-events-auto relative grid size-11 place-items-center text-[#676c6c] dark:text-[#adadad]">
            <Glyph name="more" size={24} />
          </button>
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content align="end" sideOffset={6} className="sprout-menu z-40 min-w-40 rounded-[22px] border border-black/8 bg-white/95 p-1.5 text-[15px] shadow-lg backdrop-blur-lg dark:border-white/12 dark:bg-[#262626]/95">
            <DropdownMenu.Item onSelect={pin.toggle} className={menuRow}>
              <Glyph name={pin.pinned ? "pin.slash" : "pin"} size={18} />
              {pin.pinned ? "取消置顶" : "置顶"}
            </DropdownMenu.Item>
            {kind === "static" && <DropdownMenu.Item className={menuRow}
              onSelect={() => { setFailed(false); void downloadStaticApp(reference.id).then((ok) => setFailed(!ok)); }}>
              {canDownload() ? <><Glyph name="download" size={18} /> 下载</> : <><Glyph name="share" size={18} /> 分享</>}
            </DropdownMenu.Item>}
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
    </div>
  </li>;
}

const code = new Set(["json", "jsonl", "js", "ts", "tsx", "jsx", "py", "go", "swift", "rs", "java", "c", "h", "cpp", "css", "html", "xml", "yaml", "yml", "toml", "sh", "sql"]);
const tables = new Set(["csv", "tsv", "xls", "xlsx", "numbers"]);

function fileIcon({ mediaType = "" }: Artifact, extension: string) {
  if (mediaType.startsWith("image/")) return FileImage;
  if (mediaType.startsWith("video/")) return FilePlay;
  if (mediaType.startsWith("audio/")) return FileAudio;
  return code.has(extension) ? FileBraces : tables.has(extension) ? Table : FileText;
}

/** A file by name, type and size. Pictures and videos show as `SentMedia`; a deleted one is named here. */
export function AttachmentButton({ item, mobile, onOpen, radius, fill }: { radius: string; fill?: string; item: Artifact; mobile: boolean; onOpen: () => void }) {
  const extension = /\.([a-z0-9]{1,8})$/i.exec(item.name)?.[1].toLowerCase() ?? "";
  const Icon = fileIcon(item, extension);
  const deleted = item.status === "deleted";
  return <div data-attachment={item.id} className={cn("max-w-full", deleted && "opacity-60")}>
    <RecordCard icon={<Icon size={21} />} title={item.name} radius={radius} fill={fill} open={deleted ? undefined : onOpen}
      detail={deleted ? "文件已删除" : [extension.toUpperCase(), fileSize(item.size)].filter(Boolean).join(" · ")}
      keepComposerFocus={(event) => { if (mobile && event.button === 0) event.preventDefault(); }} />
  </div>;
}

export function QuickReplies({ replies, choose, mobile }: { replies: NonNullable<Message["quickReplies"]>; choose?: (id: string) => Promise<void>; mobile: boolean }) {
  const [pending, setPending] = useState<string>();
  const [failure, setFailure] = useState("");
  const inFlight = useRef(false);

  async function select(id: string) {
    if (!choose || replies.selectedId || inFlight.current) return;
    inFlight.current = true;
    setPending(id);
    setFailure("");
    try {
      await choose(id);
    } catch (error) {
      setFailure(errorMessage(error));
    } finally {
      inFlight.current = false;
      setPending(undefined);
    }
  }

  return <div className="flex min-w-0 flex-col gap-2" role="group" aria-label="快捷回复" aria-busy={Boolean(pending)}>
    {replies.options.map((option) => (
      <Button type="button" variant="outline" key={option.id} aria-pressed={replies.selectedId === option.id}
        disabled={!choose || Boolean(replies.selectedId || pending)}
        className={cn("h-auto min-h-11 min-w-0 justify-between whitespace-normal wrap-anywhere text-start",
          replies.selectedId === option.id ? "disabled:opacity-100" : "border-dashed")}
        onMouseDown={(event) => { if (mobile && event.button === 0) event.preventDefault(); }}
        onClick={() => void select(option.id)}>
        <span>{option.text}</span>
        {replies.selectedId === option.id && <Check aria-hidden="true" data-icon="inline-end" />}
      </Button>
    ))}
    {pending && <span className="sr-only" role="status">发送快捷回复</span>}
    {failure && !replies.selectedId && <Failure message={failure} />}
  </div>;
}
