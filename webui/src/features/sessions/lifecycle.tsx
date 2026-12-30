import { Archive, ArchiveRestore, ArrowDown, ArrowLeft, ArrowUp } from "@/components/ui/icons";
import type { LucideIcon } from "lucide-react";
import { ContextMenu, Popover } from "radix-ui";
import { useEffect, useRef, useState } from "react";
import type { ReactElement } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api } from "@/client/api";
import type { Message, Session } from "@/client/api";
import { errorMessage, formatDate } from "@/client/format";
import { namedStickers } from "@/features/stickers/sticker-text";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { tapHaptic } from "@/lib/haptics";
import type { GlyphName } from "@/components/ui/glyph";
import { AlertCard } from "@/components/ui/alert-card";
import { PressMenu, pressable, pressMenuDestructive, pressMenuRow } from "@/components/ui/press-menu";
import { headerCapsule } from "@/components/ui/glass";
import { DetentSheet } from "@/components/ui/detent-sheet";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";

export type SideChatAction = "rename" | "pin" | "archive" | "restore" | "delete";
export type PinMoves = { up?: () => void; down?: () => void };
export type SideChatManagement = {
  action: (session: Session, action: SideChatAction) => void;
  pinMoves?: (session: Session) => PinMoves;
};

const sideChatMenuSurface = "sprout-menu z-60 flex w-[min(224px,calc(100vw-24px))] flex-col gap-0.5 rounded-[26px] border border-black/8 bg-white/95 p-2 shadow-[0_16px_42px_#00000030] backdrop-blur-xl dark:border-white/14 dark:bg-[#262626]/95";
const sideChatMenuItem = "justify-start text-[#101010] dark:text-[#f4f4f4]";
const deleteMenuItem = "text-red-700 hover:text-red-700 dark:text-red-400 dark:hover:text-red-400";

export function SideChatMenu({ session, action, pinMoves, row, header = false, desktop = false }: {
  session: Session;
  action: SideChatManagement["action"];
  pinMoves?: PinMoves;
  row?: ReactElement;
  header?: boolean;
  /** The desktop header's white 36 px button. */
  desktop?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const options = sideChatOptions(session, action, pinMoves, Boolean(row));

  if (row) {
    return <PressMenu label="旁聊操作" lift={session.archived ? "card" : "capsule"} items={options.map(({ type, label, icon: Icon, select }) =>
      <ContextMenu.Item key={type} className={cn(pressMenuRow, type === "delete" && pressMenuDestructive)} onSelect={select}><OptionIcon icon={Icon} />{label}</ContextMenu.Item>)}>
      {row}
    </PressMenu>;
  }

  return <Popover.Root open={open} onOpenChange={setOpen}>
    <Popover.Trigger asChild>
      <Button variant={header ? "glass" : "quiet"} type="button" size="icon-lg" aria-label={`旁聊操作：${session.title}`} title="旁聊操作" className={desktop ? cn(headerCapsule, "size-9") : undefined}
        onPointerDown={header ? tapHaptic : undefined}>
        <Glyph name="more" size={desktop ? 22 : header ? 26 : 20} />
      </Button>
    </Popover.Trigger>
    <Popover.Portal>
      <Popover.Content align="end" sideOffset={6} collisionPadding={12} aria-label="旁聊操作" className={sideChatMenuSurface}>
        {header && session.createdAt && <time dateTime={session.createdAt} className="truncate whitespace-nowrap px-4 py-2 text-sm text-stone-500 dark:text-stone-400">
          {formatDate(session.createdAt)}
        </time>}
        {options.map(({ type, label, icon: Icon, select }) => <Button key={type} type="button" size="lg" variant="ghost"
          className={cn(sideChatMenuItem, type === "delete" && deleteMenuItem)}
          onClick={() => { setOpen(false); select(); }}><OptionIcon icon={Icon} />{label}</Button>)}
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>;
}

type MenuOption = { type: string; label: string; icon: LucideIcon | GlyphName; select: () => void };

/**
 * iOS SideChatOptions: 重命名 and 删除 use its glyphs, the rest system symbols. The header menu says 删除旁聊,
 * the row's menu 删除. A row in 归档的聊天 offers only 取消归档 and 删除.
 */
export function sideChatOptions(session: Session, action: SideChatManagement["action"], pinMoves: PinMoves | undefined, row: boolean): MenuOption[] {
  const deleteTitle = row ? "删除" : "删除旁聊";
  const baseOptions: { type: SideChatAction; label: string; icon: LucideIcon | GlyphName }[] = session.archived ? row ? [
    { type: "restore", label: "取消归档", icon: Archive },
    { type: "delete", label: deleteTitle, icon: "trash" },
  ] : [
    { type: "rename", label: "重命名", icon: "edit" },
    { type: "restore", label: "恢复旁聊", icon: Archive },
    { type: "delete", label: deleteTitle, icon: "trash" },
  ] : [
    { type: "rename", label: "重命名", icon: "edit" },
    { type: "pin", label: session.pinned ? "取消置顶" : "置顶", icon: session.pinned ? "pin.slash" : "pin" },
    { type: "archive", label: "归档", icon: Archive },
    { type: "delete", label: deleteTitle, icon: "trash" },
  ];
  const options = baseOptions.map<MenuOption>(({ type, label, icon }) => ({ type, label, icon, select: () => action(session, type) }));
  if (!session.archived && session.pinned) {
    const moves: MenuOption[] = [];
    if (pinMoves?.up) moves.push({ type: "move-up", label: "向上移", icon: ArrowUp, select: pinMoves.up });
    if (pinMoves?.down) moves.push({ type: "move-down", label: "向下移", icon: ArrowDown, select: pinMoves.down });
    options.splice(2, 0, ...moves);
  }
  return options;
}

export function OptionIcon({ icon: Icon }: { icon: LucideIcon | GlyphName }) {
  return typeof Icon === "string" ? <Glyph name={Icon} size={20} data-icon="inline-start" /> : <Icon aria-hidden="true" data-icon="inline-start" className="size-5" strokeWidth={1.8} />;
}

export function SideChatActionDialog({ session, action, close, complete }: {
  session: Session; action: SideChatAction; close: () => void; complete: (session: Session | undefined) => void;
}) {
  const [title, setTitle] = useState(session.title);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const request = useRef(false);
  const label = { rename: "为对话重命名", pin: session.pinned ? "取消置顶" : "置顶旁聊", archive: "归档此聊天？", restore: "取消归档", delete: "删除这个旁聊？" }[action];
  const description = action === "delete" ? `「${session.title}」和其中的消息会被永久删除，无法恢复。`
    : action === "archive" ? "归档后仍可查看消息。有效的定时任务将移至主聊天。" : session.title;

  async function submit() {
    if (request.current || (action === "rename" && (!title.trim() || Array.from(title.trim()).length > 120))) return;
    request.current = true;
    setBusy(true);
    setError("");
    try {
      if (action === "delete") { await api.deleteSideChat(session.id); complete(undefined); }
      else complete(await api.changeSideChat(session.id, action === "rename" ? { title: title.trim() }
        : action === "pin" ? { pinned: !session.pinned } : { archived: action === "archive" }));
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setBusy(false);
      request.current = false;
    }
  }

  return <AlertCard title={label} message={action === "rename" ? undefined : description} close={close} locked={busy} submit={() => void submit()}
    action={{ label: busy ? action === "delete" ? "正在删除…" : "正在保存…" : action === "rename" ? "保存" : action === "archive" ? "归档" : action === "delete" ? "删除" : label,
      danger: action === "delete",
      disabled: action === "rename" && (!title.trim() || Array.from(title.trim()).length > 120) }}>
    {action === "rename" && <Input aria-label="旁聊名称" placeholder="旁聊名称" autoFocus value={title} onChange={(event) => setTitle(event.target.value)} required />}
    {error && <Failure message={error} />}
  </AlertCard>;
}

type ArchiveProps = {
  revision: number;
  action: SideChatManagement["action"];
  restore: (session: Session) => Promise<void>;
  back: () => void;
};

/** The archived side chats, and 取消归档 for one at a time. */
function useArchivedSideChats({ revision, restore }: Pick<ArchiveProps, "revision" | "restore">) {
  const [sessions, setSessions] = useState<Session[]>();
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  const [selectedID, setSelectedID] = useState<string>();
  const [restoring, setRestoring] = useState(false);
  const request = useRef(false);
  const [restoreError, setRestoreError] = useState<{ session: Session; message: string }>();

  async function unarchive(session: Session) {
    if (request.current) return;
    request.current = true;
    setRestoring(true);
    setRestoreError(undefined);
    try {
      await restore(session);
      setSessions((current) => current?.filter((item) => item.id !== session.id));
    } catch (failure) {
      setRestoreError({ session, message: errorMessage(failure) });
    } finally {
      request.current = false;
      setRestoring(false);
    }
  }

  useEffect(() => {
    const controller = new AbortController();
    void api.archivedSideChats(controller.signal).then((list) => {
      if (controller.signal.aborted) return;
      const archived = list.filter((session) => session.kind === "side_chat" && session.archived);
      setSessions(archived);
      setSelectedID((id) => archived.some((session) => session.id === id) ? id : undefined);
      setRestoreError((previous) => previous && archived.some((session) => session.id === previous.session.id) ? previous : undefined);
      setError("");
    }).catch((failure: unknown) => { if (!controller.signal.aborted) setError(errorMessage(failure)); });
    return () => controller.abort();
  }, [revision, retry]);

  return {
    sessions, restoring, unarchive, opened: sessions?.find((session) => session.id === selectedID), open: setSelectedID,
    /** What stands above or in place of the list: a running or failed 取消归档, a failed read, loading. */
    notices: <>
      {restoring && <Loading inline label="正在取消归档" />}
      {restoreError && <div className="mb-3 flex flex-col items-start gap-2">
        <Failure message={restoreError.message} />
        <Button type="button" variant="glass" onClick={() => void unarchive(restoreError.session)}>重试取消归档</Button>
      </div>}
      {error ? <div className="flex flex-col items-start gap-2">
        <Failure message={error} />
        <Button type="button" variant="glass" onClick={() => { setError(""); setRetry((value) => value + 1); }}>重试读取归档</Button>
      </div> : !sessions && <Loading page label="正在读取归档" />}
    </>,
    shown: error ? undefined : sessions,
    /** A row's menu: 取消归档 runs here, 删除 asks first. */
    choose: (action: SideChatManagement["action"]): SideChatManagement["action"] => (session, choice) => {
      if (request.current) return;
      if (choice === "restore") void unarchive(session);
      else action(session, choice);
    },
  };
}

/** The phone's 归档的聊天, from 数据控制. */
export function ArchivedSideChats({ revision, action, restore, back }: ArchiveProps) {
  const { shown, notices, restoring, opened, open, choose } = useArchivedSideChats({ revision, restore });
  const backButton = useRef<HTMLButtonElement>(null);
  return <Dialog open onOpenChange={(open) => { if (!open) back(); }}>
    <DialogContent motion={false} showCloseButton={false} data-testid="sprout-archive-drawer" overlayProps={{ className: "bg-transparent dark:bg-transparent" }}
      onOpenAutoFocus={(event) => { event.preventDefault(); backButton.current?.focus({ preventScroll: true }); }}
      onCloseAutoFocus={(event) => event.preventDefault()}
      className="inset-y-0 left-0 flex h-dvh w-[79vw] max-w-none translate-x-0 translate-y-0 flex-col gap-0 rounded-none bg-[#f8f8f8] p-0 text-[#101010] shadow-none ring-0 dark:bg-[#171717] dark:text-[#f4f4f4]">
      <DialogDescription className="sr-only">查看归档的旁聊</DialogDescription>
      <div className="shrink-0 px-4 pt-[calc(var(--bar-inset)+12px)] pb-6">
        <Button ref={backButton} type="button" variant="glass" size="icon-lg" aria-label="返回数据控制" onClick={back}>
          <ArrowLeft aria-hidden="true" className="size-6!" strokeWidth={1.7} />
        </Button>
      </div>
      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain px-[18px] pb-[max(24px,env(safe-area-inset-bottom))]">
        <DialogTitle className={cn("px-3 pt-2 pb-4 text-[17px] leading-6 font-semibold text-[#6f7374] dark:text-[#adadad]", !shown?.length && "sr-only")}>归档的对话</DialogTitle>
        {notices}
        {shown && (shown.length === 0 ? (
          <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2 pb-10 text-center text-[#6f7374] dark:text-[#adadad]">
            <Archive aria-hidden="true" className="mb-2 size-11 text-[#a1a4a6]" strokeWidth={1.7} />
            <p className="text-[17px] leading-6 font-semibold">暂无归档</p>
            <p className="text-[15px] leading-6">归档后的旁聊可以在这里找回。</p>
          </div>
        ) : (
          <ul className="flex flex-col gap-1">
            {shown.map((session) => <li key={session.id} className="min-w-0">
              <SideChatMenu session={session} action={choose(action)} row={<Button type="button" variant="quiet" disabled={restoring}
                className={cn("min-h-12 h-auto w-full justify-start px-3 py-2 text-start text-[17px] font-normal whitespace-normal wrap-anywhere text-[#101010] dark:text-[#f4f4f4]", pressable)}
                onClick={() => open(session.id)}>{session.title || "未命名"}</Button>} />
            </li>)}
          </ul>
        ))}
      </div>
      {opened && <DetentSheet title={opened.title || "未命名"} description="只读旁聊历史" rest={1} close={() => open(undefined)} closeLabel="关闭旁聊历史">
        <div className="flex flex-col gap-5 px-5 pt-[24px] pb-[max(24px,env(safe-area-inset-bottom))]">
          <p aria-hidden="true" className="px-12 text-center text-[17px] leading-[22px] font-semibold wrap-anywhere">{opened.title || "未命名"}</p>
          <ArchivedHistory key={opened.id} session={opened} />
        </div>
      </DetentSheet>}
    </DialogContent>
  </Dialog>;
}

/** 已归档的聊天 as the second level of the desktop's chat list; a row opens the chat's messages, read-only, in a dialog. */
export function ArchivedChatPanel({ revision, action, restore, back }: ArchiveProps) {
  const { shown, notices, restoring, unarchive, opened, open, choose } = useArchivedSideChats({ revision, restore });
  const backButton = useRef<HTMLButtonElement>(null);
  useEffect(() => backButton.current?.focus({ preventScroll: true }), []);
  return <section data-testid="chat-drawer-archive" aria-label="已归档的聊天" className="flex min-h-0 flex-1 flex-col motion-safe:animate-[sprout-page-in_120ms_cubic-bezier(.15,1,.4,1)]">
    <Button ref={backButton} type="button" variant="quiet" aria-label="返回聊天列表" title="返回聊天列表"
      className="size-9 shrink-0 rounded-full p-0 hover:bg-black/5 dark:hover:bg-white/10" onClick={back}>
      <ArrowLeft aria-hidden="true" className="size-5!" strokeWidth={1.7} />
    </Button>
    <h2 className="px-2.5 pt-3 pb-1.5 text-[13px] leading-[18px] font-medium text-[#686a6d] dark:text-[#adadad]">已归档的聊天</h2>
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain">
      {notices}
      {shown && (shown.length === 0 ? <div className="flex flex-1 flex-col items-center justify-center gap-1 pb-16 text-center">
        <Archive aria-hidden="true" className="mb-1.5 size-8 text-[#686a6d] dark:text-[#adadad]" strokeWidth={1.6} />
        <p className="text-[15px] leading-5 font-medium">暂无归档</p>
        <p className="text-[13px] leading-[17px] text-[#686a6d] dark:text-[#adadad]">归档后的旁聊可以在这里找回。</p>
      </div> : <ul className="flex flex-col gap-0.5">
        {shown.map((session) => <li key={session.id} className="group relative flex min-w-0 items-center">
          <SideChatMenu session={session} action={choose(action)} row={<Button type="button" variant="quiet" disabled={restoring}
            className="h-auto min-h-10 min-w-0 flex-1 justify-start rounded-[12px] px-2.5 py-1.5 text-start text-[15px] font-normal group-hover:pe-10" onClick={() => open(session.id)}>
            <span className="truncate">{session.title || "未命名"}</span>
          </Button>} />
          <button type="button" aria-label={`取消归档：${session.title || "未命名"}`} title="取消归档" disabled={restoring} onClick={() => void unarchive(session)}
            className="absolute end-1 grid size-8 place-items-center rounded-full text-[#686a6d] opacity-0 outline-none group-hover:opacity-100 hover:bg-black/5 focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-sky-700 dark:text-[#adadad] dark:hover:bg-white/10">
            <ArchiveRestore aria-hidden="true" className="size-[18px]" strokeWidth={1.7} />
          </button>
        </li>)}
      </ul>)}
    </div>
    {opened && <Dialog open onOpenChange={(next) => { if (!next) open(undefined); }}>
      <DialogContent className="flex max-h-[min(80dvh,720px)] max-w-[560px] flex-col gap-4 overflow-hidden rounded-[28px] p-6 pb-0">
        <DialogTitle className="pe-10 text-[18px] leading-6 font-semibold wrap-anywhere">{opened.title || "未命名"}</DialogTitle>
        <DialogDescription className="sr-only">只读旁聊历史</DialogDescription>
        <div className="-mx-2 min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pb-6"><ArchivedHistory key={opened.id} session={opened} /></div>
      </DialogContent>
    </Dialog>}
  </section>;
}

function ArchivedHistory({ session }: { session: Session }) {
  const [messages, setMessages] = useState<Message[]>();
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    void api.messages(session.id, controller.signal).then((items) => {
      if (!controller.signal.aborted) setMessages(items);
    }).catch((failure: unknown) => { if (!controller.signal.aborted) setError(errorMessage(failure)); });
    return () => controller.abort();
  }, [session.id, retry]);
  return <>{error ? <div className="flex flex-col items-start gap-2">
      <Failure message={error} />
      <Button type="button" variant="glass" onClick={() => { setError(""); setRetry((value) => value + 1); }}>重试读取历史</Button>
    </div> : !messages ? <Loading page label="正在读取历史" /> : messages.length === 0 ? <p className="px-3 text-[#6f7374] dark:text-[#adadad]">暂无消息。</p> : (
        <ol className="flex min-w-0 flex-col gap-3">
          {messages.map((message) => <li key={message.id} className="rounded-xl bg-stone-100 dark:bg-[#2c2c2e] p-3">
            <p className="text-xs text-stone-700 dark:text-[#c6c6c6]">{message.role === "user" ? "你" : "助理"} · {formatDate(message.createdAt)}</p>
            <p className="mt-1 whitespace-pre-wrap wrap-anywhere">{namedStickers(message)}</p>
          </li>)}
        </ol>
    )}</>;
}
