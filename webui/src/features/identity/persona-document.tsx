import { Bold, Check, Heading1, Heading2, Heading3, Italic, List, ListOrdered } from "@/components/ui/icons";
import { Fragment, Suspense, useEffect, useMemo, useRef, useState } from "react";
import type { RefObject } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, api } from "@/client/api";
import type { PersonaDocument, PersonaDocumentID } from "@/client/api";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { Dialog, DialogContent, DialogDescription, DialogTitle, sheetContentMotion, sheetOverlayMotion } from "@/components/ui/dialog";
import { glassSurface } from "@/components/ui/glass";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { pdfFilename } from "@/features/library/artifact-pdf";
import { canDownload, deliverFile } from "@/lib/download-file";
import { FileActions, FileText } from "@/features/library/file-detail";
import type { FileSearch } from "@/features/library/file-detail";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { useDetents } from "@/components/ui/use-detents";
import { cn } from "@/lib/utils";
import { formatMarkdown } from "./markdown-format";
import type { MarkdownFormat } from "./markdown-format";
import type { UpdateIdentity } from "./use-identity";

const documents = {
  identity: { filename: "IDENTITY.md", description: "身份资料保存助理的名称、角色和交流风格。" },
  soul: { filename: "SOUL.md", description: "人设记录助理在对话中遵循的价值观和行事习惯。" },
  memory: { filename: "MEMORY.md", description: "这里保存助理可在后续对话中参考的长期资料。你可以直接修改或移除其中的信息。" },
} as const;
const helperText = "text-sm text-stone-600 dark:text-stone-300";
// The desktop document toolbar (1200 × 800): 36 × 37 buttons in three groups, centred over the page, with thin rules between.
const formatGroups = [
  [{ format: "bold", label: "粗体", icon: Bold, weight: 2.6 }, { format: "italic", label: "斜体", icon: Italic, weight: 2 }],
  [{ format: "h1", label: "标题 1", icon: Heading1, weight: 2 }, { format: "h2", label: "标题 2", icon: Heading2, weight: 2 }, { format: "h3", label: "标题 3", icon: Heading3, weight: 2 }],
  [{ format: "bullet", label: "点符清单", icon: List, weight: 2 }, { format: "number", label: "编号清单", icon: ListOrdered, weight: 2 }],
] as const;
const toolButton = "h-[37px] w-9 rounded-full p-0 text-[#111112] hover:bg-[#f3f4f5] dark:text-[#f4f4f4] dark:hover:bg-[#2c2c2e]";
const documentText = "text-[16px] leading-[23px] text-[#111112] dark:text-[#f4f4f4]";

type DocumentState =
  | { kind: "loading" }
  | { kind: "error", message: string }
  | { kind: "ready", document: PersonaDocument };
type Export = "raw" | "pdf";
type ExportState = { kind: Export; pending: boolean; error?: string };

function readableError(error: unknown) {
  return error instanceof APIError && error.status === 403 ? "你没有权限读取此文件。" : "暂时无法读取文件，请重试。";
}

function LoadingDocument() {
  return <Loading page label="正在加载文件…" />;
}

export function PersonaDocumentDialog({ id, updateIdentity, trigger, close, onRead, connectionPaused, desktop = false }: {
  id: PersonaDocumentID;
  updateIdentity: UpdateIdentity;
  trigger: RefObject<HTMLButtonElement | null>;
  close: () => void;
  onRead: (document: PersonaDocument) => void;
  connectionPaused: boolean;
  /** Desktop: the document fills the page beside the rail, with a format toolbar and a 720 pt column. */
  desktop?: boolean;
}) {
  const [view, setView] = useState<DocumentState>({ kind: "loading" });
  const [attempt, setAttempt] = useState(0);
  const [draft, setDraft] = useState<string>();
  const [search, setSearch] = useState<FileSearch>();
  const [discard, setDiscard] = useState<"close" | "edit">();
  const [saveState, setSaveState] = useState<"saving" | "reloading">();
  const [saveError, setSaveError] = useState("");
  const [conflicted, setConflicted] = useState(false);
  const [compared, setCompared] = useState<PersonaDocument>();
  const [exportState, setExportState] = useState<ExportState>();
  const back = useRef<HTMLButtonElement>(null);
  const [sheet, setSheet] = useState<HTMLDivElement | null>(null);
  const detents = useDetents(desktop ? null : sheet, { rest: 1, grows: false, locked: Boolean(saveState), close: () => exit("close") });
  const actions = useRef<HTMLButtonElement>(null);
  const reading = useRef<HTMLDivElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const pendingFormat = useRef<MarkdownFormat>(undefined);
  const closing = useRef(false);
  const wasPaused = useRef(connectionPaused);
  const readingRequest = useRef<AbortController>(undefined);
  const operation = useRef<AbortController>(undefined);
  const transferring = useRef<AbortController>(undefined);
  const document = view.kind === "ready" ? view.document : undefined;
  const filename = document?.filename ?? documents[id].filename;
  const title = filename;
  const editing = draft !== undefined;
  const unsaved = document !== undefined && editing && document.markdown !== draft;
  const exportPending = exportState?.pending === true;

  useEffect(() => {
    const reconnected = wasPaused.current && !connectionPaused;
    wasPaused.current = connectionPaused;
    if (reconnected && !editing) setAttempt((current) => current + 1);
  }, [connectionPaused, editing]);

  useEffect(() => {
    // Keep the editor’s original version for conflict detection until the draft is resolved.
    if (editing) return;
    const controller = new AbortController();
    readingRequest.current = controller;
    void api.personaDocument(id, controller.signal).then((next) => {
      if (controller.signal.aborted) return;
      setView({ kind: "ready", document: next });
      onRead(next);
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return;
      setView({ kind: "error", message: readableError(error) });
    });
    return () => {
      controller.abort();
      readingRequest.current = undefined;
    };
  }, [attempt, editing, id, onRead]);

  useEffect(() => () => {
    operation.current?.abort();
    transferring.current?.abort();
  }, []);

  function stopExport() {
    transferring.current?.abort();
    transferring.current = undefined;
    setExportState(undefined);
  }

  function finishClosing() {
    if (closing.current) return;
    closing.current = true;
    stopExport();
    close();
  }

  function exit(mode: "close" | "edit") {
    if (operation.current || closing.current) return;
    if (unsaved) setDiscard(mode);
    else if (mode === "close") finishClosing();
    else finishEditing();
  }

  function finishEditing() {
    setDraft(undefined);
    setConflicted(false);
    setCompared(undefined);
    setSaveError("");
  }

  function closeSearch() {
    setSearch(undefined);
    actions.current?.focus({ preventScroll: true });
  }

  function beginEditing() {
    if (!document?.editable) return;
    readingRequest.current?.abort();
    stopExport();
    setSearch(undefined);
    setDraft(document.markdown);
  }

  async function save(): Promise<boolean> {
    if (!document?.editable || draft === undefined || operation.current || conflicted) return false;
    if (!unsaved) {
      finishEditing();
      return true;
    }
    const controller = new AbortController();
    operation.current = controller;
    setSaveState("saving");
    setSaveError("");
    try {
      const saved = await api.savePersonaDocument(id, draft, document.version, controller.signal);
      if (controller.signal.aborted) return false;
      setView({ kind: "ready", document: saved });
      onRead(saved);
      finishEditing();
      // Another identity endpoint still owns the structured header fields and portrait.
      if (id === "identity") {
        const next = await api.identity(controller.signal).catch(() => undefined);
        if (!controller.signal.aborted && next?.avatar) updateIdentity(next);
      }
      return true;
    } catch (error) {
      if (controller.signal.aborted) return false;
      if (error instanceof APIError && error.code === "document_changed") {
        setConflicted(true);
        setCompared(undefined);
        setSaveError("文件已在其他地方修改。你的草稿已保留，请先读取最新版。");
      } else {
        setSaveError(error instanceof APIError && error.status === 400
          ? "文件未保存。请检查文档格式后重试。"
          : "文件未保存。请重试。");
      }
      return false;
    } finally {
      if (operation.current === controller) {
        operation.current = undefined;
        setSaveState(undefined);
      }
    }
  }

  function applyFormat(format: MarkdownFormat, field: HTMLTextAreaElement) {
    const next = formatMarkdown(field.value, field.selectionStart, field.selectionEnd, format);
    setDraft(next.text);
    requestAnimationFrame(() => {
      field.focus({ preventScroll: true });
      field.setSelectionRange(next.start, next.end);
    });
  }

  function format(kind: MarkdownFormat) {
    if (!document?.editable || saveState) return;
    if (editing && editor.current) applyFormat(kind, editor.current);
    else {
      pendingFormat.current = kind;
      beginEditing();
    }
  }

  // A format chosen while reading opens the editor and applies at the end of the text.
  useEffect(() => {
    const field = editor.current;
    const kind = pendingFormat.current;
    if (!editing || !field || !kind) return;
    pendingFormat.current = undefined;
    field.setSelectionRange(field.value.length, field.value.length);
    applyFormat(kind, field);
  }, [editing]); // eslint-disable-line react-hooks/exhaustive-deps -- runs once as the editor opens.

  async function reloadLatest() {
    if (operation.current) return;
    const controller = new AbortController();
    operation.current = controller;
    setSaveState("reloading");
    try {
      const next = await api.personaDocument(id, controller.signal);
      if (controller.signal.aborted) return;
      setView({ kind: "ready", document: next });
      onRead(next);
      setCompared(next);
      setConflicted(false);
      setSaveError("");
    } catch {
      if (!controller.signal.aborted) setSaveError("无法读取最新版。你的草稿已保留，请重试。");
    } finally {
      if (operation.current === controller) {
        operation.current = undefined;
        setSaveState(undefined);
      }
    }
  }

  async function exportFile(kind: Export) {
    if (!document?.exists || transferring.current || closing.current) return;
    if (kind === "pdf" && document.pdfAvailable !== true) return;
    const controller = new AbortController();
    transferring.current = controller;
    setExportState({ kind, pending: true });
    try {
      const response = await (kind === "raw" ? api.personaDocumentRaw : api.personaDocumentPDF)(id, controller.signal);
      if (controller.signal.aborted) return;
      const name = kind === "pdf" ? pdfFilename(response.disposition, filename) : filename;
      await deliverFile(response.blob, name);
      setExportState(undefined);
    } catch (error) {
      if (controller.signal.aborted) return;
      const unavailablePDF = kind === "pdf" && error instanceof APIError && error.status === 503;
      setExportState({ kind, pending: false, error: unavailablePDF
        ? "PDF 服务暂时不可用，请重试。" : "无法下载文件，请重试。" });
    } finally {
      if (transferring.current === controller) transferring.current = undefined;
    }
  }

  const shareData = useMemo(() => document?.exists && typeof navigator.share === "function"
    ? { files: [new File([document.markdown], filename, { type: "text/markdown" })], title: filename }
    : undefined, [document, filename]);
  const canShare = Boolean(shareData && navigator.canShare?.(shareData));

  function share() {
    if (!canShare || !shareData) {
      void exportFile("raw");
      return;
    }
    void navigator.share(shareData).catch((error: unknown) => {
      if (!(error instanceof DOMException && error.name === "AbortError")) {
        setExportState({ kind: "raw", pending: false, error: "无法打开系统分享，可以下载原文件。" });
      }
    });
  }

  const about = desktop
    // Each file opens with a grey, left-ruled note about what the file is.
    ? <blockquote className="border-s-[3px] border-[#e5e5e5] ps-[22px] text-[16px] leading-[23px] text-[#686a6d] dark:border-[#3a3a3c] dark:text-[#adadad]">
      {documents[id].description} 这段说明不会写入文件。
    </blockquote>
    : <p className={cn("italic leading-relaxed", helperText)}>
      {documents[id].description} 这段说明不会写入文件。
    </p>;

  const menu = {
    trigger: actions, canShare, share, disabled: Boolean(saveState) || !editing && !document?.exists,
    search: { open: () => setSearch((current) => current ?? { query: "", index: 0 }), focus: () => searchInput.current?.focus({ preventScroll: true }) },
    save: canDownload() ? () => void exportFile("raw") : undefined,
    pdf: document?.pdfAvailable === true ? { start: () => void exportFile("pdf"), disabled: exportPending } : undefined,
    cancelEditing: editing ? () => exit("edit") : undefined,
  };

  const desktopHeader = <header className="relative flex h-[59px] shrink-0 items-start ps-5 pe-3 pt-[11px]">
    <DialogTitle className="flex h-[37px] min-w-0 items-center truncate text-[15px] leading-5 font-medium text-[#111112] dark:text-[#f4f4f4]">{title}</DialogTitle>
    {document?.editable && <div role="toolbar" aria-label="格式" className="absolute start-1/2 top-[11px] flex -translate-x-1/2 items-center gap-0.5">
      {formatGroups.map((group, index) => <Fragment key={index}>
        {index > 0 && <span aria-hidden="true" className="mx-[5px] h-4 w-px bg-[#e5e5e5] dark:bg-[#3a3a3c]" />}
        {group.map(({ format: kind, label, icon: Icon, weight }) => (
          <Button key={kind} type="button" variant="quiet" aria-label={label} title={label} className={toolButton}
            disabled={Boolean(saveState) || conflicted} onMouseDown={(event) => event.preventDefault()} onClick={() => format(kind)}>
            <Icon aria-hidden="true" className="size-[18px]!" strokeWidth={weight} />
          </Button>
        ))}
      </Fragment>)}
    </div>}
    <div className="ms-auto flex items-center gap-2">
      {editing && <Button type="button" variant="quiet" aria-label="完成编辑" title="完成编辑" className={toolButton}
        onClick={() => void save()} disabled={Boolean(saveState) || conflicted}>
        <Check aria-hidden="true" className="size-[18px]!" />
      </Button>}
      <FileActions kind="persona" desktop {...menu} />
      <Button ref={back} type="button" variant="quiet" aria-label="关闭" title="关闭" className={toolButton}
        onClick={() => exit("close")} disabled={Boolean(saveState)}>
        <DesktopIcon name="x" size={20} />
      </Button>
    </div>
  </header>;

  return <Dialog open onOpenChange={(open) => { if (!open) exit("close"); }}>
    <DialogContent ref={setSheet} motion={desktop} showCloseButton={false} data-testid="sprout-persona-document"
      overlayProps={{ className: desktop ? "bg-transparent dark:bg-transparent" : cn("bg-black/20 dark:bg-black/45", sheetOverlayMotion) }}
      onOpenAutoFocus={(event) => { event.preventDefault(); back.current?.focus({ preventScroll: true }); }}
      onCloseAutoFocus={(event) => { event.preventDefault(); trigger.current?.focus({ preventScroll: true }); }}
      onEscapeKeyDown={(event) => {
        event.preventDefault();
        if (!discard) {
          if (search) closeSearch();
          else exit(editing ? "edit" : "close");
        }
      }}
      className={desktop
        ? "top-0 right-0 bottom-0 left-[78px] flex h-auto w-auto max-w-none translate-x-0 translate-y-0 flex-col gap-0 overflow-hidden rounded-none bg-white p-0 shadow-none ring-0 dark:bg-[#171717]"
        : cn("flex min-h-0 flex-col gap-0 bg-[#f8f8f8] dark:bg-[#171717]", detents.className, sheetContentMotion)}>
      <DialogDescription className="sr-only">查看和编辑助理文档</DialogDescription>
      {desktop ? desktopHeader : (
        <header className="grid shrink-0 grid-cols-[1fr_minmax(0,auto)_1fr] items-center gap-2 px-4 pt-[var(--bar-inset)] pb-3">
          <Button ref={back} type="button" variant="glass" size="icon-lg" aria-label="关闭文件" onClick={() => exit("close")} disabled={Boolean(saveState)}>
            <Glyph name="close" size={24} />
          </Button>
          <DialogTitle className="truncate text-center text-base font-semibold">{title}</DialogTitle>
          <div className={cn("flex justify-self-end rounded-full", document?.editable && glassSurface)}>
            {document?.editable && (editing
              ? <Button type="button" variant="quiet" size="icon-lg" aria-label="完成编辑" onClick={() => void save()} disabled={Boolean(saveState) || conflicted}>
                <Check aria-hidden="true" />
              </Button>
              : <Button type="button" variant="quiet" size="icon-lg" aria-label="编辑文件" onClick={beginEditing}>
                <Glyph name="edit" size={18} />
              </Button>)}
            <FileActions kind="persona" grouped={document?.editable} {...menu} />
          </div>
        </header>
      )}

      {exportState && <div className="mx-auto flex w-full max-w-3xl shrink-0 flex-wrap items-center gap-2 px-5 pb-2 sm:px-8">
        {exportPending ? <>
          <p role="status" className={helperText}>{exportState.kind === "pdf" ? "正在生成 PDF…" : "正在下载文件…"}</p>
          <Button type="button" variant="outline" size="sm" onClick={stopExport}>取消下载</Button>
        </> : <>
          {exportState.error && <Failure message={exportState.error} />}
          <Button type="button" variant="outline" size="sm" onClick={() => void exportFile(exportState.kind)}>重试下载</Button>
        </>}
      </div>}

      {view.kind === "loading" && <LoadingDocument />}
      {view.kind === "error" && <div className="mx-auto flex w-full max-w-3xl flex-col items-start gap-3 p-5 sm:p-8">
        <Failure message={view.message} />
        <Button type="button" variant="outline" onClick={() => { setView({ kind: "loading" }); setAttempt((current) => current + 1); }}>重试</Button>
      </div>}
      {document && (editing ? (
        <div className={desktop ? "flex min-h-0 flex-1 flex-col px-6 pt-[81px]" : "flex min-h-0 flex-1 flex-col px-5 pb-[max(1rem,env(safe-area-inset-bottom))] sm:px-8"}>
          {desktop && <div className="mx-auto mb-[38px] w-full max-w-[720px] shrink-0">{about}</div>}
          <div className={cn("mx-auto flex w-full shrink-0 flex-col items-start gap-2", desktop ? "max-w-[720px] empty:hidden" : "max-w-3xl py-2")}>
            {saveError && <Failure message={saveError} />}
            {conflicted && <Button type="button" size="sm" variant="outline" disabled={Boolean(saveState)}
              onClick={() => void reloadLatest()}>读取最新版</Button>}
            {compared && <details className={cn("max-w-full", helperText)}>
              <summary className="cursor-pointer">草稿已保留，查看服务端最新版</summary>
              <pre data-selectable="" className="mt-2 max-h-36 overflow-auto wrap-anywhere whitespace-pre-wrap">{compared.markdown || "服务端文件为空。"}</pre>
            </details>}
            {saveState && <p role="status" className={helperText}>{saveState === "saving" ? "正在保存…" : "正在读取最新版…"}</p>}
          </div>
          <textarea ref={editor} aria-label="Markdown 原文" value={draft} onChange={(event) => setDraft(event.target.value)}
            spellCheck={false} autoCorrect="off" autoCapitalize="off" disabled={saveState === "saving"} autoFocus={desktop && !pendingFormat.current}
            className={desktop
              ? cn("mx-auto min-h-0 w-full max-w-[720px] flex-1 resize-none bg-transparent pb-20 outline-none", documentText)
              : "mx-auto min-h-0 w-full max-w-3xl flex-1 resize-none bg-transparent py-2 font-mono text-sm leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-sky-700 dark:focus-visible:ring-sky-400"} />
          {!desktop && <Button type="button" size="sm" variant="quiet" className="mt-1 self-center" onClick={() => exit("edit")}
            disabled={Boolean(saveState)}>取消编辑</Button>}
        </div>
      ) : document.exists ? (
        <Suspense fallback={<LoadingDocument />}>
          {desktop
            // Edits in place: a click in the text (not a selection) opens the editor.
            ? <div className="flex min-h-0 flex-1 flex-col" onClick={document.editable ? (event) => {
              if ((event.target as HTMLElement).closest("[role=search], button, input, a")) return;
              if (window.getSelection()?.isCollapsed === false) return;
              beginEditing();
            } : undefined}>
              <FileText page text={document.markdown} markdown reading={reading} input={searchInput} search={search} setSearch={setSearch}
                closeSearch={closeSearch} intro={about} bottomSearch passiveLinks />
            </div>
            : <FileText text={document.markdown} markdown reading={reading} input={searchInput} search={search} setSearch={setSearch}
              closeSearch={closeSearch} intro={about} bottomSearch passiveLinks />}
        </Suspense>
      ) : (
        <div className={desktop ? "mx-auto flex w-full max-w-[720px] flex-col gap-[38px] px-6 pt-[81px]" : "mx-auto flex w-full max-w-3xl flex-col gap-6 p-5 sm:p-8"}>
          {about}
          <p role="status" className={helperText}>文件尚未创建。</p>
        </div>
      ))}

      {discard && <ConfirmSheet title="放弃未保存的修改？" message="关闭后会丢弃此文档的草稿。" action="放弃修改" cancel="继续编辑" close={() => setDiscard(undefined)}
        confirm={() => {
          const target = discard;
          setDiscard(undefined);
          if (target === "close") finishClosing();
          else finishEditing();
        }} />}
    </DialogContent>
  </Dialog>;
}
