import { ArrowDownToLine, ChevronDown, ChevronLeft, ChevronUp, CircleArrowDown, Download, Search } from "@/components/ui/icons";
import { DropdownMenu } from "radix-ui";
import { Fragment, lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ReactNode, RefObject } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, api, observeConversationEvents } from "@/client/api";
import type { Artifact } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { barButton, DesktopBar } from "@/components/ui/desktop-bar";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { desktopMenuDanger, desktopMenuPanel, desktopMenuRow, desktopMenuRule } from "@/components/ui/desktop-menu";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { Input } from "@/components/ui/input";
import { pressMenuDestructive, pressMenuPanel, pressMenuRow } from "@/components/ui/press-menu";
import { SlidePage } from "@/components/ui/slide-page";
import { cn } from "@/lib/utils";
import { canDownload, shareFile } from "@/lib/download-file";
import { AudioBar } from "./audio-bar";
import { copyImage } from "./media-actions";
import { useArtifactPDF } from "./use-artifact-pdf";

const Markdown = lazy(() => import("react-markdown"));
const textBlock = "h1,h2,h3,h4,h5,h6,p,li,pre,[data-file-search-line]";

export type ItemPreview = { name: string; remoteURL: string; sessionID?: string; artifact?: Artifact; remove?: () => Promise<void> } | { name: string; blob: File };
type Document = { text?: string; source?: File; url: string; image?: boolean; video?: boolean; audio?: boolean; poster?: string };
export type FileSearch = { query: string; index: number };
type FilePin = { pinned: boolean; toggle: () => void };

export function previewArtifact(sessionID: string, artifact: Artifact, remove?: () => Promise<void>): ItemPreview {
  return { name: artifact.name, remoteURL: api.artifactURL(sessionID, artifact.id), sessionID, artifact, remove };
}

const textual = (type: string) => /^(text\/|application\/(json|xml)$)/.test(type);

type FileDetailProps = {
  item: ItemPreview; close: () => void; backLabel?: string; pin?: FilePin; closes?: boolean;
  /** Desktop: the bar of an opened app or file, with 关闭 at its end. */
  desktop?: boolean;
  /** What the desktop bar starts with. */
  lead?: ReactNode;
};

/**
 * One file. In the library it is a page pushed from the right. `plain` is the page alone, for a caller that brings the surface.
 */
export function FileDetail({ close, form = "page", ...props }: FileDetailProps & { form?: "page" | "plain" }) {
  if (form === "plain") return <FileDetailPage {...props} close={close} closes />;
  return <SlidePage close={close} motion={!props.desktop}>{(dismiss) => <FileDetailPage {...props} close={dismiss} />}</SlidePage>;
}

function FileDetailPage({ item, close, backLabel = "返回文件列表", pin, closes = false, desktop = false, lead }: FileDetailProps) {
  const [document, setDocument] = useState<Document>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [deleted, setDeleted] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [removeError, setRemoveError] = useState("");
  const [search, setSearch] = useState<FileSearch>();
  const [actionStatus, setActionStatus] = useState<{ message: string; failed?: boolean }>();
  const back = useRef<HTMLButtonElement>(null);
  const actions = useRef<HTMLButtonElement>(null);
  const download = useRef<HTMLAnchorElement>(null);
  const reading = useRef<HTMLDivElement>(null);
  const queryInput = useRef<HTMLInputElement>(null);
  const remoteURL = "remoteURL" in item ? item.remoteURL : undefined;
  const local = "blob" in item ? item.blob : undefined;
  const artifact = "artifact" in item ? item.artifact : undefined;
  const sessionID = "sessionID" in item ? item.sessionID : undefined;
  const remove = "remove" in item ? item.remove : undefined;
  const unavailable = deleted || artifact?.status === "deleted";
  const video = artifact?.mediaType === "video/mp4" || Boolean(local && (local.type === "video/mp4" || /\.mp4$/i.test(local.name)));
  const audio = Boolean(artifact?.mediaType.startsWith("audio/"));
  const filename = item.name.split("/").at(-1) || item.name;
  const media = Boolean(document?.image || document?.video || document?.audio);
  const textFile = !unavailable && !error && document?.text !== undefined ? document : undefined;
  const pdf = useArtifactPDF(sessionID, artifact, textFile?.source?.size, () => setDeleted(true));
  const { cancel: cancelPDF } = pdf;
  const markDeleted = useCallback(() => { cancelPDF(); setDeleted(true); }, [cancelPDF]);

  useLayoutEffect(() => { back.current?.focus({ preventScroll: true }); }, []);

  useEffect(() => {
    if (unavailable) return;
    const controller = new AbortController();
    let objectURL: string | undefined;
    async function load() {
      if ((video || audio) && remoteURL) {
        const response = await fetch(remoteURL, { method: "HEAD", cache: "no-store", signal: controller.signal });
        if (!response.ok) throw new APIError(video ? "无法打开此视频。" : "无法打开此音频。", response.status);
        if (controller.signal.aborted) return;
        const poster = sessionID && artifact?.hasThumbnail ? api.artifactURL(sessionID, artifact.id, true) : undefined;
        setDocument({ url: remoteURL, video, audio, poster });
        return;
      }
      const blob = remoteURL ? await getFile(remoteURL, controller.signal) : local;
      if (!blob || controller.signal.aborted) return;
      const image = Boolean(artifact?.mediaType.startsWith("image/") || local?.type.startsWith("image/"));
      const readable = !video && ((remoteURL && (!artifact || textual(artifact.mediaType))) || (blob.size <= 256_000
        && (/^(text\/|application\/(json|xml)$)/i.test(blob.type) || /\.(md|markdown|txt|csv|json|log)$/i.test(item.name))));
      const text = readable ? await blob.text() : undefined;
      if (controller.signal.aborted) return;
      objectURL = URL.createObjectURL(blob);
      const source = readable ? new File([blob], filename, { type: artifact?.mediaType || blob.type }) : undefined;
      setDocument({ text, source, url: objectURL, image, video });
    }
    void load().catch((failure: unknown) => {
      if (!controller.signal.aborted) {
        if (failure instanceof APIError && failure.status === 410) markDeleted();
        else setError(errorMessage(failure));
      }
    });
    return () => { controller.abort(); if (objectURL) URL.revokeObjectURL(objectURL); };
  }, [remoteURL, sessionID, local, item.name, filename, attempt, artifact?.mediaType, artifact?.id, artifact?.hasThumbnail, unavailable, video, audio, markDeleted]);

  useEffect(() => {
    if (!sessionID || !artifact?.id || unavailable) return;
    const id = artifact.id;
    const controller = new AbortController();
    const check = () => {
      void api.artifact(sessionID, id, controller.signal).then((next) => {
        if (!controller.signal.aborted && next.id === id && next.status === "deleted") markDeleted();
      }).catch(() => undefined);
    };
    const stop = observeConversationEvents(sessionID, (event) => {
      if (event.type !== "artifact.updated" || !event.data || typeof event.data !== "object" || !("artifactId" in event.data)
          || event.data.artifactId !== id) return;
      if ("operation" in event.data && event.data.operation === "deleted") markDeleted();
      else check();
    }, (connected) => { if (connected) check(); });
    window.addEventListener("online", check);
    return () => { stop(); controller.abort(); window.removeEventListener("online", check); };
  }, [sessionID, artifact?.id, unavailable, markDeleted]);

  function dismiss() {
    cancelPDF();
    close();
  }

  const shareData = textFile?.source ? { files: [textFile.source], title: filename } : undefined;
  const canShare = Boolean(shareData && typeof navigator.share === "function" && navigator.canShare?.(shareData));

  function startPDF() {
    void pdf.start();
  }

  function closeSearch() {
    setSearch(undefined);
    actions.current?.focus({ preventScroll: true });
  }

  async function copy() {
    if (textFile?.text === undefined) return;
    const text = textFile.text === "" ? "" : reading.current?.innerText ?? textFile.text;
    try {
      await copyText(text);
      setActionStatus({ message: "已复制文字" });
    } catch {
      setActionStatus({ message: "无法复制文字，可选中文本后复制。", failed: true });
    }
  }

  async function contents() {
    const response = await fetch(document!.url, { credentials: "same-origin" });
    if (!response.ok) throw new Error("无法读取文件。");
    return await response.blob();
  }

  function actionFailed(failure: unknown) {
    setActionStatus({ message: errorMessage(failure), failed: true });
  }

  function copyPicture() {
    void copyImage(contents()).then(() => setActionStatus({ message: "已复制到剪贴板" }), actionFailed);
  }

  async function share() {
    setActionStatus(undefined);
    if (!shareData || !canShare) {
      await contents().then((blob) => shareFile(blob, filename)).catch(actionFailed);
      return;
    }
    try {
      await navigator.share(shareData);
    } catch (failure) {
      if (!(failure instanceof DOMException && failure.name === "AbortError")) {
        setActionStatus({ message: canDownload() ? "无法打开系统分享。可以下载原文件后分享。" : "无法打开系统分享，请再试一次。", failed: true });
      }
    }
  }

  const tools = <>
    {document && !unavailable && <Button asChild variant={desktop ? "quiet" : "glass"} size="icon-lg" className={cn(desktop && barButton, (!media || !canDownload()) && "hidden")}>
      <a ref={download} href={(document.video || document.audio) && remoteURL ? remoteURL + "?download=1" : document.url} download={filename} title="下载文件" aria-label="下载文件"><ArrowDownToLine aria-hidden="true" /></a>
    </Button>}
    {!unavailable && (document || pin || remove) && <FileActions kind="library" desktop={desktop} trigger={actions} canShare={!textFile || canShare} pin={pin}
      search={textFile && { open: () => setSearch((current) => current ?? { query: "", index: 0 }), focus: () => queryInput.current?.focus({ preventScroll: true }) }}
      share={document && !error ? () => void share() : undefined}
      copy={textFile && (() => void copy())} copyImage={document?.image && !error ? copyPicture : undefined}
      save={document && !media && canDownload() ? () => download.current?.click() : undefined}
      pdf={textFile && pdf.offered ? { start: startPDF, disabled: !pdf.allowed } : undefined}
      remove={remove && (() => { setRemoveError(""); setConfirm(true); })} />}
  </>;

  return <section aria-label="文件详情" data-testid="library-file-detail"
    onKeyDown={(event) => {
      if (event.key !== "Escape" || event.defaultPrevented || !event.currentTarget.contains(event.target as Node)) return;
      if (search && textFile) closeSearch();
      else dismiss();
    }}
    className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
    {desktop ? <DesktopBar lead={lead} title={filename} close={dismiss} closeRef={back} closeLabel="关闭文件">{tools}</DesktopBar>
      : <header data-testid="library-file-navbar" className="grid shrink-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-3 px-4 py-3 pt-[var(--bar-inset)] md:px-6">
        <Button ref={back} type="button" variant="glass" size="icon-lg" aria-label={closes ? "关闭文件" : backLabel} onClick={dismiss}>
          {closes ? <Glyph name="close" size={24} /> : <ChevronLeft aria-hidden="true" />}
        </Button>
        <h1 title={filename} className="min-w-0 truncate text-center text-base font-semibold">{filename}</h1>
        <div className="flex min-w-11 gap-1">{tools}</div>
      </header>}
    <div data-testid="library-file-body" className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      {actionStatus && !unavailable && <div className="mx-auto w-full max-w-3xl shrink-0 px-5 pb-2 sm:px-8">
        {actionStatus.failed ? <Failure message={actionStatus.message} /> : <p role="status" className="text-sm text-stone-600 dark:text-[#adadad]">{actionStatus.message}</p>}
      </div>}
      {pdf.status && <div className="mx-auto flex w-full max-w-3xl shrink-0 flex-wrap items-center gap-2 px-5 pb-2 sm:px-8">
        {pdf.status.kind === "pending" ? <>
          <p role="status" className="text-sm text-muted-foreground">正在生成 PDF…</p>
          <Button type="button" variant="outline" size="sm" onClick={cancelPDF}>取消下载 PDF</Button>
        </> : <>
          <Failure message={pdf.status.retryUntil !== undefined ? `${pdf.status.message} 请稍后重试。` : pdf.status.message} />
          <Button type="button" variant="outline" size="sm" disabled={!pdf.allowed} onClick={startPDF}>重试下载 PDF</Button>
        </>}
      </div>}
      {unavailable ? <p role="status" className="mx-auto mt-8 text-sm text-stone-600 dark:text-[#adadad]">文件已删除。</p> : error ? <div className="mx-auto flex w-full max-w-3xl flex-col items-start gap-3 px-5 pt-8">
        <Failure message={error} />
        <Button type="button" variant="outline" onClick={() => { setError(""); setAttempt((value) => value + 1); }}>重试</Button>
      </div> : !document ? <Opening /> : document.text !== undefined ? (
        <Suspense fallback={<Opening />}>
          <FileText text={document.text} markdown={/\.(md|markdown)$/i.test(filename)} reading={reading} input={queryInput}
            search={search} setSearch={setSearch} closeSearch={closeSearch} />
        </Suspense>
      ) : (
        <div className="sprout-arrive min-h-0 flex-1 overflow-y-auto overscroll-contain p-5 pb-[calc(20px+var(--sprout-dock,0px))] sm:p-8 sm:pb-[calc(32px+var(--sprout-dock,0px))]">
          <div className="mx-auto max-w-3xl">
            {document.video ? <video src={document.url} poster={document.poster} className="mx-auto w-full max-w-full rounded-xl bg-black" aria-label={filename}
              controls playsInline preload="metadata" onError={() => setError("无法在此浏览器播放该视频。可下载原文件。" )} />
              : document.audio && artifact && sessionID ? <div className="flex justify-center"><AudioBar item={artifact} sessionID={sessionID} radius="20px" /></div>
              : document.image ? <img src={document.url} alt={filename} className="mx-auto max-w-full object-contain" /> : (
              <p className="text-sm text-stone-600 dark:text-[#adadad]">可下载文件并在设备上打开。</p>
            )}
          </div>
        </div>
      )}
    </div>
    {confirm && !unavailable && <ConfirmSheet title="删除文件？" message={`${filename} 将永久删除。`} action="删除" pending={removing} error={removeError}
      close={() => setConfirm(false)} confirm={() => {
        if (!remove) return;
        cancelPDF();
        setRemoving(true);
        void remove().then(() => { setConfirm(false); close(); }).catch((failure: unknown) => {
          setRemoveError(errorMessage(failure));
        }).finally(() => setRemoving(false));
      }} />}
  </section>;
}

/**
 * The … menu of a file. Its items and symbols follow the iOS page it stands for (`WorkspaceFileDetail.swift`); an
 * action left out is not shown.
 * - library: 置顶, 在文件中搜索, 分享, 复制文字, 保存到文件, 下载为 PDF, 删除
 * - system: 搜索, 分享, 复制文字, 存储到文件, 下载为 PDF, then 删除 below a divider
 * - persona: 搜索, 下载, then 下载为 PDF and 分享 below a divider; while editing only 取消编辑
 */
export function FileActions({ kind, trigger, canShare = true, pin, search, share, copy, copyImage, save, pdf, remove, cancelEditing, disabled, grouped = false, desktop = false }: {
  kind: "library" | "system" | "persona";
  trigger: RefObject<HTMLButtonElement | null>;
  /** false when the browser has no file sharing: 分享 then downloads the original and says so. */
  canShare?: boolean;
  pin?: FilePin;
  search?: { open: () => void; focus: () => void };
  share?: () => void;
  copy?: () => void;
  copyImage?: () => void;
  save?: () => void;
  pdf?: { start: () => void; disabled: boolean };
  remove?: () => void;
  cancelEditing?: () => void;
  disabled?: boolean;
  grouped?: boolean;
  /** The desktop editor toolbar: a 36 × 37 quiet button with the ellipsis, named 更多操作. */
  desktop?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const touch = useRef(false);
  const focusInput = useRef(false);
  const icon = { "aria-hidden": true, className: "size-[18px]", strokeWidth: 1.8 } as const;
  const divider = <DropdownMenu.Separator className={desktopMenuRule} />;
  const item = (label: string, symbol: ReactNode, action: () => void, options: { disabled?: boolean; destructive?: boolean } = {}) => (
    <DropdownMenu.Item key={label} className={desktop ? cn(desktopMenuRow, options.destructive && desktopMenuDanger) : cn(pressMenuRow, options.destructive && pressMenuDestructive)} disabled={options.disabled} onSelect={action}>
      {symbol}{label}
    </DropdownMenu.Item>
  );
  const items = {
    pin: pin && item(pin.pinned ? "取消置顶" : "置顶", <Glyph name={pin.pinned ? "pin.slash" : "pin"} size={18} />, pin.toggle),
    search: search && item(kind === "library" ? "在文件中搜索" : "搜索", <Search {...icon} />, () => { focusInput.current = true; search.open(); }),
    share: share && item(canShare ? "分享" : "分享（下载原文件）", <Glyph name="share" size={18} />, share),
    copy: copy && item("复制文字", <Glyph name="copy" size={18} />, copy),
    copyImage: copyImage && item("复制", <Glyph name="copy" size={18} />, copyImage),
    save: save && (kind === "persona" ? item("下载", <CircleArrowDown {...icon} />, save)
      : kind === "system" ? item("存储到文件", <Glyph name="folder" size={18} />, save)
      : item("保存到文件", <Download {...icon} />, save)),
    pdf: pdf && item("下载为 PDF", <Download {...icon} />, pdf.start, { disabled: pdf.disabled }),
    remove: remove && item("删除", <Glyph name="trash" size={18} />, remove, { destructive: true }),
  };

  return <DropdownMenu.Root modal={false} open={open} onOpenChange={setOpen}>
    <DropdownMenu.Trigger asChild disabled={disabled}>
      <Button ref={trigger} type="button" variant={grouped || desktop ? "quiet" : "glass"} size="icon-lg" aria-label={desktop ? "更多操作" : "文件操作"}
        className={desktop ? "h-[37px] w-9 rounded-full text-[#111112] hover:bg-[#f3f4f5] dark:text-[#f4f4f4] dark:hover:bg-[#2c2c2e]" : undefined}
        onPointerDown={(event) => {
          touch.current = event.pointerType === "touch";
          if (touch.current) event.preventDefault();
        }}
        onClick={() => {
          if (!touch.current) return;
          touch.current = false;
          setOpen((previous) => !previous);
        }}>{desktop ? <DesktopIcon name="ellipsis" size={20} /> : <Glyph name="more" size={grouped ? 22 : 26} className="text-[#111112] dark:text-[#f4f4f4]" />}</Button>
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content aria-label="文件操作" align="end" sideOffset={5} collisionPadding={12}
        onCloseAutoFocus={(event) => {
          if (!focusInput.current) return;
          focusInput.current = false;
          event.preventDefault();
          search?.focus();
        }}
        className={desktop ? desktopMenuPanel : cn(pressMenuPanel, "z-50")}>
        {cancelEditing ? item("取消编辑", <Glyph name="close" size={18} />, cancelEditing)
          : kind === "persona" ? <>{items.search}{items.save}{divider}{items.pdf}{items.share}</>
          : kind === "system" ? <>{items.search}{items.copyImage}{items.share}{items.copy}{items.save}{items.pdf}{items.remove && divider}{items.remove}</>
          : <>{items.pin}{items.search}{items.copyImage}{items.share}{items.copy}{items.save}{items.pdf}{items.remove}</>}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>;
}

export function FileText({ text, markdown, reading, input, search, setSearch, closeSearch, intro, bottomSearch = false, passiveLinks = false, page = false }: {
  text: string;
  markdown: boolean;
  reading: RefObject<HTMLDivElement | null>;
  input: RefObject<HTMLInputElement | null>;
  search?: FileSearch;
  setSearch: (search: FileSearch) => void;
  closeSearch: () => void;
  intro?: ReactNode;
  bottomSearch?: boolean;
  passiveLinks?: boolean;
  /** The desktop document page: a 720 pt column with its own type and grey-ruled quotes. */
  page?: boolean;
}) {
  const term = search?.query.trim() ?? "";
  const [matches, setMatches] = useState<HTMLElement[]>([]);
  const index = search && matches.length ? Math.min(search.index, matches.length - 1) : undefined;
  const searchingPlainText = Boolean(term && !markdown);
  const lines = useMemo(() => searchingPlainText ? text.split("\n") : undefined, [searchingPlainText, text]);
  const markup = useMemo(() => markdown && text ? (
    <Markdown skipHtml components={{
      img: ({ alt }) => alt ? <span>{alt}</span> : null,
      ...(passiveLinks ? { a: ({ children }) => <span>{children}</span> } : {}),
    }}>{text}</Markdown>
  ) : null, [markdown, text, passiveLinks]);

  useLayoutEffect(() => {
    setMatches(term && text && reading.current ? matchingBlocks(reading.current, term) : []);
  }, [reading, term, text, markdown]);

  useLayoutEffect(() => {
    const active = index === undefined ? undefined : matches[index];
    if (!active) return;
    active.dataset.fileSearchMatch = "";
    active.scrollIntoView({ block: "center", inline: "nearest" });
    return () => { delete active.dataset.fileSearchMatch; };
  }, [index, matches]);

  function move(step: number) {
    if (!search || index === undefined || matches.length < 2) return;
    setSearch({ ...search, index: (index + matches.length + step) % matches.length });
  }

  const searchBar = search && <div role="search" aria-label="文件内搜索" className="mx-auto flex w-full max-w-3xl shrink-0 items-center gap-1 px-4 pb-2 sm:px-6">
      <Input ref={input} type="search" variant="glass" aria-label="在文件中搜索" placeholder="在文件中搜索" autoFocus
        value={search.query} onChange={(event) => setSearch({ query: event.target.value, index: 0 })}
        onKeyDown={(event) => {
          if (event.key !== "Enter" || event.nativeEvent.isComposing) return;
          event.preventDefault();
          move(event.shiftKey ? -1 : 1);
        }} />
      {term && <output aria-live="polite" className="shrink-0 whitespace-nowrap px-1 text-xs text-stone-600 dark:text-[#adadad]">
        {index === undefined ? "无结果" : `${index + 1}/${matches.length}`}
      </output>}
      <Button type="button" variant="quiet" size="icon-lg" aria-label="上一个结果" disabled={matches.length < 2} onClick={() => move(-1)}><ChevronUp aria-hidden="true" /></Button>
      <Button type="button" variant="quiet" size="icon-lg" aria-label="下一个结果" disabled={matches.length < 2} onClick={() => move(1)}><ChevronDown aria-hidden="true" /></Button>
      <Button type="button" variant="quiet" size="icon-lg" aria-label="关闭搜索" onClick={closeSearch}><Glyph name="close" size={18} /></Button>
    </div>;

  return <>
    {!bottomSearch && searchBar}
    <div className={page ? "min-h-0 flex-1 overflow-y-auto overscroll-contain px-6 pt-[81px] pb-20" : "sprout-arrive min-h-0 flex-1 overflow-y-auto overscroll-contain p-5 pb-[calc(20px+var(--sprout-dock,0px))] sm:p-8 sm:pb-[calc(32px+var(--sprout-dock,0px))]"}>
      {intro && <div className={page ? "mx-auto mb-[38px] max-w-[720px]" : "mx-auto mb-6 max-w-3xl"}>{intro}</div>}
      <div ref={reading} data-selectable="" className={cn(page ? "mx-auto max-w-[720px]" : "mx-auto max-w-3xl", "[&_[data-file-search-match]]:bg-amber-200/70 dark:[&_[data-file-search-match]]:bg-amber-800/65")}>
        {text === "" ? <p className="text-sm text-stone-600 dark:text-[#adadad]">文件为空。</p> : markdown ? (
          <div className={page ? "flex min-w-0 flex-col gap-[18px] text-[16px] leading-[23px] text-[#111112] wrap-anywhere dark:text-[#f4f4f4] [&_a]:underline [&_blockquote]:border-s-[3px] [&_blockquote]:border-[#e5e5e5] [&_blockquote]:ps-[22px] [&_blockquote]:text-[#686a6d] dark:[&_blockquote]:border-[#3a3a3c] dark:[&_blockquote]:text-[#adadad] [&_h1]:text-[30px] [&_h1]:leading-9 [&_h1]:font-semibold [&_h2]:text-[24px] [&_h2]:leading-8 [&_h2]:font-semibold [&_h3]:text-[20px] [&_h3]:leading-7 [&_h3]:font-semibold [&_li+li]:mt-2 [&_ol]:list-decimal [&_ol]:ps-6 [&_pre]:overflow-auto [&_pre]:rounded-xl [&_pre]:bg-[#f3f4f5] dark:[&_pre]:bg-[#2c2c2e] [&_pre]:p-3 [&_strong]:font-semibold [&_ul]:list-disc [&_ul]:ps-6" : "flex min-w-0 flex-col gap-4 text-base leading-relaxed wrap-anywhere [&_a]:underline [&_blockquote]:border-s-2 [&_blockquote]:ps-4 [&_h1]:text-3xl [&_h1]:font-bold [&_h2]:text-2xl [&_h2]:font-bold [&_h3]:text-xl [&_h3]:font-semibold [&_li+li]:mt-2 [&_ol]:list-decimal [&_ol]:ps-6 [&_pre]:overflow-auto [&_pre]:rounded-xl [&_pre]:bg-stone-200/70 dark:[&_pre]:bg-[#2c2c2e] [&_pre]:p-3 [&_ul]:list-disc [&_ul]:ps-6"}>
            {markup}
          </div>
        ) : <pre className="text-sm leading-relaxed wrap-anywhere whitespace-pre-wrap">{lines ? lines.map((line, index) => (
          <Fragment key={index}>{index > 0 && "\n"}<span data-file-search-line>{line}</span></Fragment>
        )) : text}</pre>}
      </div>
    </div>
    {bottomSearch && searchBar}
  </>;
}

function matchingBlocks(root: HTMLElement, query: string) {
  const literal = new RegExp(query.replace(/[.*+?^\${}()|[\]\\]/g, "\\$&"), "iu");
  const blocks = new Map<HTMLElement, string>();
  const walker = root.ownerDocument.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const block = node.parentElement?.closest<HTMLElement>(textBlock) ?? root;
    blocks.set(block, (blocks.get(block) ?? "") + node.nodeValue);
  }
  return Array.from(blocks, ([block, text]) => literal.test(text) ? block : undefined)
    .filter((block): block is HTMLElement => Boolean(block));
}

async function copyText(text: string) {
  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(text);
    return;
  }
  const field = document.createElement("textarea");
  field.readOnly = true;
  field.value = text;
  field.className = "fixed start-0 top-0 size-px opacity-0";
  document.body.append(field);
  field.select();
  try {
    if (!document.execCommand("copy")) throw new Error("Clipboard unavailable");
  } finally {
    field.remove();
  }
}

export function Opening() {
  return <Loading page label="正在加载文件…" />;
}

async function getFile(url: string, signal: AbortSignal) {
  const response = await fetch(url, { signal });
  if (!response.ok) {
    const failure: { error?: string } | null = await response.json().catch(() => null);
    throw new APIError(failure?.error || "无法打开文件。", response.status);
  }
  return response.blob();
}
