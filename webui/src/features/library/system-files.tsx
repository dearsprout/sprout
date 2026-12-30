import { LoaderCircle } from "lucide-react";
import { ArrowDownToLine, ArrowUpDown, Check, ChevronLeft, EllipsisVertical, FileBraces, FileImage, FilePlay, FileText as FileGlyph, FileText as FileTextGlyph, Folder as FolderGlyph, Images, Pencil, X } from "@/components/ui/icons";
import { ContextMenu, DropdownMenu } from "radix-ui";
import { Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import { Failure } from "@/components/ui/feedback";
import { APIError } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { barButton, DesktopBar } from "@/components/ui/desktop-bar";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { PromptSheet } from "@/components/ui/form-sheet";
import { Glyph } from "@/components/ui/glyph";
import { SlidePage } from "@/components/ui/slide-page";
import { PressMenu, pressable, pressMenuDestructive, pressMenuPanel, pressMenuRow } from "@/components/ui/press-menu";
import { canDownload, deliverFile, shareFile } from "@/lib/download-file";
import { copyImage } from "@/features/library/media-actions";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { cn } from "@/lib/utils";
import { FileActions, FileText, Opening } from "@/features/library/file-detail";
import type { FileSearch } from "@/features/library/file-detail";
import type { FsEntry, FsPage } from "./fs-api";
import {
  fsAPI, fsBinaries, fsBytes, fsCanChange, fsExtension, fsImages, fsIsPersona, fsParent, fsReadLimit, fsSize, fsSubtitle, fsThumbnails,
  fsUploadLimit, fsURL, fsVideos, watchFs,
} from "./fs-api";

type Sort = "name" | "kind" | "date";
const sortTitles: Record<Sort, string> = { name: "名称", kind: "类型", date: "日期" };
const sortKey = "sprout.system-files.sort.v1";
const muted = "text-[#00040996] dark:text-[#adadad]";

function readSort(): Sort {
  try {
    const value = localStorage.getItem(sortKey);
    return value === "kind" || value === "date" ? value : "name";
  } catch { return "name"; }
}

/** Folders stay ahead of files in every order. */
function ordered(entries: FsEntry[], sort: Sort) {
  return [...entries].sort((a, b) => {
    const folders = Number(b.kind === "directory") - Number(a.kind === "directory");
    if (folders) return folders;
    if (sort === "kind" && fsExtension(a.name) !== fsExtension(b.name)) return fsExtension(a.name) < fsExtension(b.name) ? -1 : 1;
    if (sort === "date" && a.modifiedAtMs !== b.modifiedAtMs) return b.modifiedAtMs - a.modifiedAtMs;
    return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" }) || (a.path < b.path ? -1 : 1);
  });
}

/** The desktop 系统文件 type column: 文件夹, Text for plain text, otherwise the kind or extension. */
function kindLabel(entry: FsEntry) {
  if (entry.kind === "directory") return "文件夹";
  const ext = fsExtension(entry.name);
  if (["md", "markdown", "txt", "log"].includes(ext)) return "Text";
  if (ext === "json" || ext === "jsonl") return "JSON";
  if (fsImages.has(ext)) return "图片";
  if (fsVideos.has(ext)) return "视频";
  return ext ? ext.toUpperCase() : "文件";
}

const weekdays = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];

/** The desktop 上次修改: the time today, the weekday within the last week, then the date. */
function modifiedLabel(ms: number) {
  if (!ms) return "";
  const date = new Date(ms);
  const now = new Date();
  const day = (value: Date) => new Date(value.getFullYear(), value.getMonth(), value.getDate()).valueOf();
  const days = Math.round((day(now) - day(date)) / 86_400_000);
  if (days === 0) return `${String(date.getHours()).padStart(2, "0")}:${String(date.getMinutes()).padStart(2, "0")}`;
  if (days > 0 && days < 7) return weekdays[date.getDay()];
  return date.getFullYear() === now.getFullYear()
    ? `${date.getMonth() + 1}月${date.getDate()}日`
    : `${date.getFullYear()}/${date.getMonth() + 1}/${date.getDate()}`;
}

// Desktop (1200 × 800): columns 名称 / 类型 / 上次修改 / 大小 at 12, 402, 526 and 666 pt into a 774 pt table.
const fileColumns = "grid grid-cols-[minmax(0,1fr)_124px_140px_108px] items-center ps-3 pe-2";

function identity() {
  return typeof crypto.randomUUID === "function" ? crypto.randomUUID() : `${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

/** “系统文件”: the instance's file root, shared by every session. Folders push; the chevron expands one in place. */
export function SystemFiles({ close, desktop = false, lead }: {
  close: () => void;
  /** What the bar over an opened file starts with on the desktop. */
  lead?: ReactNode;
  /** Desktop: the library page layout with a 名称 / 类型 / 上次修改 / 大小 table. */
  desktop?: boolean;
}) {
  const [stack, setStack] = useState<{ path: string; title: string }[]>([{ path: "", title: "系统文件" }]);
  const [file, setFile] = useState<FsEntry>();
  const open = (entry: FsEntry) => setStack((current) => [...current, { path: entry.path, title: entry.name }]);

  // Every opened folder stays mounted under the next one, so going back shows it at once and where it was scrolled.
  return <SlidePage close={close} motion={!desktop}>{(dismiss) => (
    <section aria-label="系统文件" data-testid="system-files" className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      {stack.map((folder, index) => {
        const covered = index < stack.length - 1 || Boolean(file);
        const page = (goBack: () => void) => <Folder desktop={desktop} path={folder.path} title={folder.title} goBack={goBack} covered={covered}
          openFolder={open} openFile={setFile} />;
        return <Fragment key={folder.path}>{index === 0 ? page(dismiss)
          : <SlidePage motion={!desktop} close={() => setStack((current) => current.slice(0, index))}>{page}</SlidePage>}</Fragment>;
      })}
      {file && <SlidePage key={file.path} motion={!desktop} close={() => setFile(undefined)}>
        {(leave) => <SystemFile entry={file} close={leave} desktop={desktop} lead={lead} />}
      </SlidePage>}
    </section>
  )}</SlidePage>;
}

function Folder({ desktop, path, title, goBack, covered, openFolder, openFile }: {
  desktop: boolean; path: string; title: string; goBack: () => void;
  /** Another page lies over this one. */
  covered: boolean;
  openFolder: (entry: FsEntry) => void; openFile: (entry: FsEntry) => void;
}) {
  const [page, setPage] = useState<FsPage>();
  const [failure, setFailure] = useState("");
  const [revision, setRevision] = useState(0);
  const [sort, setSort] = useState(readSort);
  const [expanded, setExpanded] = useState<Record<string, FsPage>>({});
  const [expanding, setExpanding] = useState<string>();
  const [notice, setNotice] = useState<{ message: string; failed?: boolean }>();
  const [uploading, setUploading] = useState(0);
  const [renaming, setRenaming] = useState<FsEntry>();
  const [deleting, setDeleting] = useState<FsEntry>();
  const back = useRef<HTMLButtonElement>(null);
  const files = useRef<HTMLInputElement>(null);
  const photos = useRef<HTMLInputElement>(null);
  const expandedPaths = useRef<string[]>([]);
  expandedPaths.current = Object.keys(expanded);
  const refresh = useCallback(() => setRevision((value) => value + 1), []);
  useLayoutEffect(() => { if (!covered) back.current?.focus({ preventScroll: true }); }, [covered]);

  function leaveOnEscape(event: KeyboardEvent) {
    if (event.key !== "Escape" || event.defaultPrevented || covered) return;
    event.preventDefault();
    goBack();
  }
  const uploadFolder = path === "workspace/user" || path.startsWith("workspace/user/") ? path : "workspace/user";

  useEffect(() => {
    const controller = new AbortController();
    const timer = setTimeout(() => {
      void (async () => {
        try {
          const next = await fsAPI.listAll(path, controller.signal);
          const open: Record<string, FsPage> = {};
          for (const folder of expandedPaths.current) {
            const children = await fsAPI.listAll(folder, controller.signal).catch(() => undefined);
            if (children) open[folder] = children;
          }
          if (controller.signal.aborted) return;
          setPage(next);
          setExpanded(open);
          setFailure("");
        } catch (error) {
          if (!controller.signal.aborted) setFailure(errorMessage(error));
        }
      })();
    }, revision ? 200 : 0);
    return () => { clearTimeout(timer); controller.abort(); };
  }, [path, revision]);

  useEffect(() => watchFs(path, refresh), [path, refresh]);

  useEffect(() => {
    if (!notice || notice.failed) return;
    const timer = setTimeout(() => setNotice(undefined), 4000);
    return () => clearTimeout(timer);
  }, [notice]);

  const rows = useMemo(() => {
    const result: { entry: FsEntry; depth: number }[] = [];
    const add = (entries: FsEntry[], depth: number) => {
      for (const entry of ordered(entries, sort)) {
        result.push({ entry, depth });
        const children = expanded[entry.path];
        if (entry.kind === "directory" && children) add(children.entries, depth + 1);
      }
    };
    add(page?.entries ?? [], 0);
    return result;
  }, [page, expanded, sort]);

  async function toggle(entry: FsEntry) {
    if (expanded[entry.path]) {
      setExpanded(({ [entry.path]: _, ...rest }) => rest);
      return;
    }
    setExpanding(entry.path);
    try {
      const children = await fsAPI.listAll(entry.path);
      setExpanded((current) => ({ ...current, [entry.path]: children }));
    } catch (error) {
      setNotice({ message: errorMessage(error), failed: true });
    } finally {
      setExpanding(undefined);
    }
  }

  async function upload(list: FileList | null) {
    for (const blob of Array.from(list ?? [])) {
      if (blob.size > fsUploadLimit) {
        setNotice({ message: `“${blob.name}”超过 32 MB，无法上传。`, failed: true });
        continue;
      }
      setUploading((value) => value + 1);
      const id = identity();
      const ext = fsExtension(blob.name);
      const stem = ext ? blob.name.slice(0, -(ext.length + 1)) : blob.name;
      let name = blob.name;
      try {
        for (let attempt = 1; ; attempt++) {
          try {
            await fsAPI.upload(blob, name, `${uploadFolder}/${name}`, `web-${id}-${attempt}`);
            setNotice({ message: uploadFolder === path ? `已上传“${name}”。` : `已上传“${name}”到 ${uploadFolder}。` });
            refresh();
            break;
          } catch (error) {
            // A taken name gets a number; the new path is a new upload identity.
            if (!(error instanceof APIError && error.status === 409) || attempt >= 20) throw error;
            name = ext ? `${stem} ${attempt + 1}.${ext}` : `${stem} ${attempt + 1}`;
          }
        }
      } catch (error) {
        setNotice({ message: `无法上传“${blob.name}”：${errorMessage(error)}`, failed: true });
      } finally {
        setUploading((value) => value - 1);
      }
    }
  }

  async function rename(entry: FsEntry, name: string) {
    if (!name || name === entry.name) return;
    if (name.includes("/") || name === "." || name === "..") throw new Error("名称不能包含“/”。");
    const parent = fsParent(entry.path);
    await fsAPI.rename(entry.path, parent ? `${parent}/${name}` : name);
    setExpanded(({ [entry.path]: _, ...rest }) => rest);
    refresh();
  }

  async function remove(entry: FsEntry) {
    await fsAPI.remove(entry.path, entry.kind === "directory");
    setExpanded(({ [entry.path]: _, ...rest }) => rest);
    refresh();
  }

  const pickers = <>
    <input ref={files} type="file" multiple aria-label="选择要上传的文件" className="hidden"
      onChange={(event) => { void upload(event.currentTarget.files); event.currentTarget.value = ""; }} />
    <input ref={photos} type="file" multiple accept="image/*,video/*" aria-label="选择要上传的照片或视频" className="hidden"
      onChange={(event) => { void upload(event.currentTarget.files); event.currentTarget.value = ""; }} />
  </>;

  function chooseSort(value: string) {
    const next = value === "kind" || value === "date" ? value : "name";
    setSort(next);
    try { localStorage.setItem(sortKey, next); } catch { /* This tab keeps the order. */ }
  }

  if (desktop) return <div inert={covered} onKeyDown={leaveOnEscape} className="flex min-h-0 flex-1 flex-col">
    <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-16" data-testid="system-files-list">
      <header className="sticky top-0 z-10 flex items-start justify-between gap-3 bg-[#fcfcfc]/95 px-4 pt-[42px] pb-4 backdrop-blur-[36px] md:px-16 dark:bg-[#171717]/95">
        <div className="flex min-w-0 items-center gap-1">
          {path && <Button ref={back} type="button" variant="quiet" size="icon" aria-label="返回上一级" onClick={goBack}
            className="-ms-10 size-9 rounded-full text-[#111112] dark:text-[#f4f4f4]"><ChevronLeft aria-hidden="true" className="size-5!" /></Button>}
          <h1 title={title} className="truncate text-[34px] leading-[40px] font-medium">{title}</h1>
        </div>
        <div className="flex items-center gap-2">
          {uploading > 0 && <p role="status" className={cn("flex items-center gap-1.5 text-[13px]", muted)}>
            <LoaderCircle aria-hidden="true" className="size-4 motion-safe:animate-spin" />正在上传…</p>}
          <DropdownMenu.Root modal={false}>
            <DropdownMenu.Trigger asChild>
              <Button type="button" variant="quiet" size="icon" aria-label="更多" title="更多" data-testid="system-files-more"
                className="size-9 rounded-full bg-[#efefef] text-[#111112] hover:bg-[#e8e8e8] dark:bg-white/10 dark:text-[#f2f2f4] dark:hover:bg-white/15">
                <DesktopIcon name="ellipsis" size={20} />
              </Button>
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content align="end" sideOffset={8} collisionPadding={12} className={pressMenuPanel}>
                <DropdownMenu.Item className={pressMenuRow} onSelect={() => files.current?.click()}><Glyph name="share" size={18} />上传文件</DropdownMenu.Item>
                <DropdownMenu.Item className={pressMenuRow} onSelect={() => photos.current?.click()}><Images aria-hidden="true" className="size-[18px]" strokeWidth={1.8} />上传照片或视频</DropdownMenu.Item>
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
          {pickers}
        </div>
      </header>
      <div className="px-1 md:px-[54px]">
        {page ? <>
          {notice && <div className="px-3 pb-2">{notice.failed ? <Failure message={notice.message} /> : <p role="status" className={cn("text-[13px]", muted)}>{notice.message}</p>}</div>}
          <div className={cn(fileColumns, "h-[56px] items-end pb-[7px] text-[13px] leading-[18px] text-[#686a6d] dark:text-[#adadad]")}>
            {([["name", "名称"], ["kind", "类型"], ["date", "上次修改"]] as const).map(([option, label]) => (
              <button key={option} type="button" aria-pressed={sort === option} title={`按${label}排序`} onClick={() => chooseSort(option)}
                className={cn("justify-self-start rounded outline-none hover:text-[#111112] focus-visible:ring-2 focus-visible:ring-sky-700 dark:hover:text-[#f4f4f4]",
                  sort === option && "font-medium text-[#111112] dark:text-[#f4f4f4]")}>{label}</button>
            ))}
            <span>大小</span>
          </div>
          {page.entries.length === 0 && <p className={cn("px-3 pt-16 text-center text-sm", muted)}>文件夹为空。</p>}
          <ul aria-label={`${title}中的文件`} className="flex flex-col gap-px">
            {rows.map(({ entry }) => <li key={entry.path} className="group relative">
              <button type="button" data-testid={`system-files-row-${entry.path}`}
                onClick={() => entry.kind === "directory" ? openFolder(entry) : openFile(entry)}
                className={cn(fileColumns, "h-12 w-full rounded-[10px] text-start text-[14px] leading-5 text-[#111112] outline-none hover:bg-[#f3f4f5] focus-visible:ring-2 focus-visible:ring-sky-700 dark:text-[#f4f4f4] dark:hover:bg-white/[0.06]")}>
                <span className="-ms-2.5 flex min-w-0 items-center gap-2.5">
                  <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-[8px] bg-[#ededee] text-[#111112] dark:bg-white/10 dark:text-[#f4f4f4]">
                    <DesktopIcon name={entry.kind === "directory" ? "folder" : "document"} size={17} />
                  </span>
                  <span className="truncate">{entry.name}</span>
                </span>
                <span className={cn("truncate", muted)}>{kindLabel(entry)}</span>
                <span className={cn("truncate", muted)}>{modifiedLabel(entry.modifiedAtMs)}</span>
                <span className={cn("truncate", muted)}>{entry.kind === "directory" ? "" : fsSize(entry.size)}</span>
              </button>
              {fsCanChange(entry) && entry.kind !== "directory" && <DropdownMenu.Root modal={false}>
                <DropdownMenu.Trigger asChild>
                  <button type="button" aria-label={`${entry.name}操作`} data-testid={`system-files-actions-${entry.path}`}
                    className="absolute end-1.5 top-1/2 grid size-8 -translate-y-1/2 place-items-center rounded-full text-[#111112] opacity-0 outline-none group-hover:opacity-100 hover:bg-black/5 focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-sky-700 data-[state=open]:opacity-100 dark:text-[#f4f4f4]">
                    <DesktopIcon name="ellipsis" size={18} />
                  </button>
                </DropdownMenu.Trigger>
                <DropdownMenu.Portal>
                  <DropdownMenu.Content align="end" sideOffset={2} collisionPadding={12} className={pressMenuPanel}>
                    <DropdownMenu.Item className={pressMenuRow} onSelect={() => setRenaming(entry)}><Pencil aria-hidden="true" className="size-[18px]" strokeWidth={1.8} />重命名</DropdownMenu.Item>
                    <DropdownMenu.Item className={cn(pressMenuRow, pressMenuDestructive)} onSelect={() => setDeleting(entry)}><Glyph name="trash" size={18} />删除</DropdownMenu.Item>
                  </DropdownMenu.Content>
                </DropdownMenu.Portal>
              </DropdownMenu.Root>}
            </li>)}
          </ul>
          {page.nextCursor && <p className={cn("px-3 py-3 text-[13px]", muted)}>文件较多，仅显示前 {page.entries.length} 项。</p>}
        </> : failure ? <div className="flex flex-col items-start gap-3 px-3 pt-8">
          <Failure message={failure} />
          <Button type="button" variant="outline" onClick={refresh}>重试</Button>
        </div> : <Opening />}
      </div>
    </div>
    {renaming && <RenameDialog entry={renaming} close={() => setRenaming(undefined)} rename={(name) => rename(renaming, name)} />}
    {deleting && <ConfirmDelete entry={deleting} close={() => setDeleting(undefined)} remove={() => remove(deleting)} />}
  </div>;

  return <div inert={covered} onKeyDown={leaveOnEscape} className="flex min-h-0 flex-1 flex-col">
    <header className="grid shrink-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-3 px-4 py-3 pt-[var(--bar-inset)] md:px-6">
      <Button ref={back} type="button" variant="glass" size="icon-lg" aria-label={path ? "返回上一级" : "关闭系统文件"} onClick={goBack}>
        <ChevronLeft aria-hidden="true" />
      </Button>
      <h1 title={title} className="min-w-0 truncate text-center text-base font-semibold">{title}</h1>
      <DropdownMenu.Root modal={false}>
        <DropdownMenu.Trigger asChild>
          <Button type="button" variant="glass" size="icon-lg" aria-label="更多" data-testid="system-files-more">
            <Glyph name="more" size={26} className="text-[#111112] dark:text-[#f4f4f4]" />
          </Button>
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content align="end" sideOffset={5} collisionPadding={12} className={pressMenuPanel}>
            <DropdownMenu.Item className={pressMenuRow} onSelect={() => files.current?.click()}><Glyph name="share" size={18} />上传文件</DropdownMenu.Item>
            <DropdownMenu.Item className={pressMenuRow} onSelect={() => photos.current?.click()}><Images aria-hidden="true" className="size-[18px]" strokeWidth={1.8} />从相机胶卷上传</DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
      {pickers}
    </header>
    <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[calc(16px+var(--sprout-dock,0px))]" data-testid="system-files-list">
      <div className="mx-auto w-full max-w-3xl">
        {page ? <>
          <div className="flex items-center gap-2 ps-[15px] pe-1.5 pt-1 pb-2">
            <h2 className="text-[17px] font-semibold">{sortTitles[sort]}</h2>
            {uploading > 0 && <p role="status" className={cn("flex items-center gap-1.5 text-[13px]", muted)}>
              <LoaderCircle aria-hidden="true" className="size-4 motion-safe:animate-spin" />正在上传…</p>}
            <DropdownMenu.Root modal={false}>
              <DropdownMenu.Trigger asChild>
                <Button type="button" variant="quiet" size="icon-lg" aria-label="排序方式" className="ms-auto"><ArrowUpDown aria-hidden="true" className="size-5!" /></Button>
              </DropdownMenu.Trigger>
              <DropdownMenu.Portal>
                <DropdownMenu.Content align="end" sideOffset={5} collisionPadding={12} className={pressMenuPanel}>
                  <DropdownMenu.RadioGroup value={sort} onValueChange={chooseSort}>
                    {(Object.keys(sortTitles) as Sort[]).map((option) => <DropdownMenu.RadioItem key={option} value={option} className={pressMenuRow}>
                      <Check aria-hidden="true" className={cn("size-4", sort !== option && "invisible")} />{sortTitles[option]}
                    </DropdownMenu.RadioItem>)}
                  </DropdownMenu.RadioGroup>
                </DropdownMenu.Content>
              </DropdownMenu.Portal>
            </DropdownMenu.Root>
          </div>
          {notice && <div className="px-[15px] pb-2">{notice.failed ? <Failure message={notice.message} /> : <p role="status" className={cn("text-[13px]", muted)}>{notice.message}</p>}</div>}
          {page.entries.length === 0 && <p className={cn("px-[15px] pt-16 text-center text-sm", muted)}>文件夹为空。</p>}
          <ul aria-label={`${title}中的文件`}>
            {rows.map(({ entry, depth }) => <PressMenu key={entry.path} label={`${entry.name}操作`} disabled={!fsCanChange(entry)} items={<>
              <ContextMenu.Item className={pressMenuRow} onSelect={() => setRenaming(entry)}><Pencil aria-hidden="true" className="size-[18px]" strokeWidth={1.8} />重命名</ContextMenu.Item>
              <ContextMenu.Item className={cn(pressMenuRow, pressMenuDestructive)} onSelect={() => setDeleting(entry)}><Glyph name="trash" size={18} />删除</ContextMenu.Item>
            </>}><li className={cn("flex min-h-[62px] items-center pe-1.5", pressable)} style={{ paddingInlineStart: 13 + depth * 16 }}>
              <button type="button" className="flex min-h-[62px] min-w-0 flex-1 items-center gap-2.5 text-start outline-none focus-visible:rounded-xl focus-visible:ring-2 focus-visible:ring-sky-700"
                data-testid={`system-files-row-${entry.path}`} onClick={() => entry.kind === "directory" ? openFolder(entry) : openFile(entry)}>
                <FileIcon entry={entry} />
                <span className="flex min-w-0 flex-col">
                  <span className="truncate text-[17px] leading-[22px] font-medium">{entry.name}</span>
                  <span className={cn("truncate text-[15px] leading-5", muted)}>
                    {entry.kind === "directory" ? expanded[entry.path] ? `${expanded[entry.path].entries.length}${expanded[entry.path].nextCursor ? "+" : ""}项` : "文件夹" : fsSubtitle(entry)}
                  </span>
                </span>
              </button>
              {entry.kind === "directory" ? (
                <button type="button" aria-label={expanded[entry.path] ? `收起${entry.name}` : `展开${entry.name}`} aria-expanded={Boolean(expanded[entry.path])}
                  data-testid={`system-files-expand-${entry.path}`} onClick={() => void toggle(entry)}
                  className="grid size-11 shrink-0 place-items-center rounded-full outline-none focus-visible:ring-2 focus-visible:ring-sky-700">
                  {expanding === entry.path ? <LoaderCircle aria-hidden="true" className={cn("size-4 motion-safe:animate-spin", muted)} />
                    : <span aria-hidden="true" className={cn("grid size-[19px] place-items-center rounded-full text-white",
                      expanded[entry.path] ? "bg-[#0264d4] dark:bg-[#1493ff]" : "bg-[#a9a9ae] dark:bg-[#6a6a70]")}>
                      <ChevronLeft className={cn("size-3.5! stroke-[3]", expanded[entry.path] ? "-rotate-90" : "rotate-180")} />
                    </span>}
                </button>
              ) : fsCanChange(entry) ? (
                <DropdownMenu.Root modal={false}>
                  <DropdownMenu.Trigger asChild>
                    <button type="button" aria-label={`${entry.name}操作`} data-testid={`system-files-actions-${entry.path}`}
                      className={cn("grid size-11 shrink-0 place-items-center rounded-full outline-none focus-visible:ring-2 focus-visible:ring-sky-700", muted)}>
                      <EllipsisVertical aria-hidden="true" className="size-4" />
                    </button>
                  </DropdownMenu.Trigger>
                  <DropdownMenu.Portal>
                    <DropdownMenu.Content align="end" sideOffset={2} collisionPadding={12} className={pressMenuPanel}>
                      <DropdownMenu.Item className={pressMenuRow} onSelect={() => setRenaming(entry)}><Pencil aria-hidden="true" className="size-[18px]" strokeWidth={1.8} />重命名</DropdownMenu.Item>
                      <DropdownMenu.Item className={cn(pressMenuRow, pressMenuDestructive)} onSelect={() => setDeleting(entry)}><Glyph name="trash" size={18} />删除</DropdownMenu.Item>
                    </DropdownMenu.Content>
                  </DropdownMenu.Portal>
                </DropdownMenu.Root>
              ) : <span className="size-11 shrink-0" />}
            </li></PressMenu>)}
          </ul>
          {page.nextCursor && <p className={cn("px-[15px] py-3 text-[13px]", muted)}>文件较多，仅显示前 {page.entries.length} 项。</p>}
        </> : failure ? <div className="flex flex-col items-start gap-3 px-5 pt-8">
          <Failure message={failure} />
          <Button type="button" variant="outline" onClick={refresh}>重试</Button>
        </div> : <Opening />}
      </div>
    </div>
    {renaming && <RenameDialog entry={renaming} close={() => setRenaming(undefined)} rename={(name) => rename(renaming, name)} />}
    {deleting && <ConfirmDelete entry={deleting} close={() => setDeleting(undefined)} remove={() => remove(deleting)} />}
  </div>;
}

function FileIcon({ entry }: { entry: FsEntry }) {
  const [thumbnail, setThumbnail] = useState(true);
  const ext = fsExtension(entry.name);
  if (entry.kind === "directory") {
    return <span aria-hidden="true" className="mx-0.5 grid h-[30px] w-9 shrink-0 place-items-center">
      <FolderGlyph size={38} strokeWidth={1.3} className="fill-[#74b8fa] text-[#3a8bef]" />
    </span>;
  }
  if (thumbnail && fsThumbnails.has(ext)) {
    return <img src={`${fsURL("thumbnail", entry.path)}?v=${entry.modifiedAtMs}`} alt="" loading="lazy" onError={() => setThumbnail(false)}
      className="mx-0.5 h-10 w-9 shrink-0 rounded-lg object-cover" />;
  }
  const [Icon, color] = ext === "json" || ext === "jsonl" ? [FileBraces, "text-[#4447c9]"]
    : ["md", "markdown", "txt", "log"].includes(ext) ? [FileTextGlyph, "text-[#6e7b8f]"]
    : fsVideos.has(ext) ? [FilePlay, "text-[#8a8a90]"]
    : fsImages.has(ext) ? [FileImage, "text-[#8e9aaf]"]
    : [FileGlyph, "text-[#8a8a90]"];
  return <span aria-hidden="true" className="mx-[5px] grid h-[38px] w-[30px] shrink-0 place-items-center">
    <Icon size={38} strokeWidth={1.3} className={color} />
  </span>;
}

function RenameDialog({ entry, close, rename }: { entry: FsEntry; close: () => void; rename: (name: string) => Promise<void> }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const folder = entry.kind === "directory";
  const dot = folder ? -1 : entry.name.lastIndexOf(".");
  return <PromptSheet title="重命名" detail={folder ? "修改文件夹名称。" : "修改文件名称。"} label="名称" initial={entry.name} selection={dot > 0 ? dot : undefined}
    pending={busy} error={error} close={close} confirm={(name) => {
      setBusy(true);
      setError("");
      void rename(name).then(close, (failure: unknown) => setError(errorMessage(failure))).finally(() => setBusy(false));
    }} />;
}

function ConfirmDelete({ entry, close, remove }: { entry: FsEntry; close: () => void; remove: () => Promise<void> }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return <ConfirmSheet title={`删除“${entry.name}”？`} action="删除" pending={busy} error={error} close={close}
    message={entry.kind === "directory" ? "文件夹及其中的所有文件将被永久删除，无法恢复。" : "文件将被永久删除，无法恢复。"}
    confirm={() => {
      setBusy(true);
      setError("");
      void remove().then(close, (failure: unknown) => setError(errorMessage(failure))).finally(() => setBusy(false));
    }} />;
}

type Loaded = { kind: "text"; text: string; truncated: boolean; version?: string } | { kind: "image" | "video" | "other" };

/** A file of the system file root: text and Markdown (editable), images, video; anything else downloads. */
function SystemFile({ entry: initial, close, desktop, lead }: { entry: FsEntry; close: () => void; desktop: boolean; lead?: ReactNode }) {
  const [entry, setEntry] = useState(initial);
  const [loaded, setLoaded] = useState<Loaded>();
  const [error, setError] = useState("");
  const [deleted, setDeleted] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [draft, setDraft] = useState<string>();
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [confirm, setConfirm] = useState(false);
  const [search, setSearch] = useState<FileSearch>();
  const [status, setStatus] = useState<{ message: string; failed?: boolean }>();
  const [pdfOffered, setPDFOffered] = useState(false);
  const [pdfBusy, setPDFBusy] = useState(false);
  const back = useRef<HTMLButtonElement>(null);
  const actions = useRef<HTMLButtonElement>(null);
  const reading = useRef<HTMLDivElement>(null);
  const queryInput = useRef<HTMLInputElement>(null);
  const editing = useRef(false);
  editing.current = draft !== undefined || saving;
  const ext = fsExtension(entry.name);
  const media = fsImages.has(ext) || fsVideos.has(ext);
  const raw = `${fsURL("raw", entry.path)}?v=${entry.modifiedAtMs}`;

  useLayoutEffect(() => { back.current?.focus({ preventScroll: true }); }, []);

  useEffect(() => {
    const controller = new AbortController();
    void (async () => {
      try {
        const fresh = await fsAPI.stat(entry.path, controller.signal);
        if (controller.signal.aborted) return;
        setEntry(fresh);
        const kind = fsExtension(fresh.name);
        if (fsImages.has(kind)) { setLoaded({ kind: "image" }); return; }
        if (fsVideos.has(kind)) { setLoaded({ kind: "video" }); return; }
        const read = await fsAPI.read(fresh.path, fsReadLimit, controller.signal);
        if (controller.signal.aborted) return;
        const truncated = !read.eof && read.len < fresh.size;
        let text = read.text;
        if (text === undefined && truncated) {
          const bytes = fsBytes(read);
          try {
            new TextDecoder("utf-8", { fatal: true }).decode(bytes.subarray(0, Math.max(0, bytes.length - 4)));
            text = new TextDecoder().decode(bytes);
          } catch { /* Not text. */ }
        }
        // Valid UTF-8 is not enough: NUL bytes or a document/archive format mean a binary file.
        if (fsBinaries.has(kind) || text?.slice(0, 8192).includes("\0")) text = undefined;
        setLoaded(text === undefined ? { kind: "other" } : { kind: "text", text, truncated, version: read.version ?? fresh.version });
        setError("");
      } catch (failure) {
        if (controller.signal.aborted) return;
        if (failure instanceof APIError && failure.status === 404) setDeleted(true);
        else setError(errorMessage(failure));
      }
    })();
    return () => controller.abort();
  }, [entry.path, attempt]);

  useEffect(() => watchFs(entry.path, (event) => {
    if (event?.operation === "deleted") setDeleted(true);
    else if (!editing.current) setAttempt((value) => value + 1);
  }), [entry.path]);

  useEffect(() => {
    if (!["md", "markdown", "txt"].includes(ext)) return;
    const controller = new AbortController();
    void fsAPI.capabilities(controller.signal).then((value) => setPDFOffered(Boolean(value.pdf))).catch(() => undefined);
    return () => controller.abort();
  }, [ext]);

  const text = loaded?.kind === "text" ? loaded : undefined;
  const source = useMemo(() => text ? new File([text.text], entry.name, { type: "text/plain" }) : undefined, [text, entry.name]);
  const shareData = source ? { files: [source], title: entry.name } : undefined;
  const canShare = Boolean(shareData && typeof navigator.share === "function" && navigator.canShare?.(shareData));

  async function contents() {
    const response = await fetch(raw, { credentials: "same-origin" });
    if (!response.ok) throw new Error("无法读取文件。");
    return await response.blob();
  }

  function actionFailed(failure: unknown) {
    setStatus({ message: errorMessage(failure), failed: true });
  }

  function download() {
    const link = document.createElement("a");
    link.href = raw;
    link.download = entry.name;
    link.click();
  }

  async function save() {
    if (draft === undefined) return;
    setSaving(true);
    setSaveError("");
    try {
      await fsAPI.write(entry.path, draft, fsIsPersona(entry) ? text?.version : undefined);
      setDraft(undefined);
      setAttempt((value) => value + 1);
    } catch (failure) {
      setSaveError(failure instanceof APIError && failure.status === 409 ? "文件已在别处更新。请复制你的修改，取消后重新打开。" : errorMessage(failure));
    } finally {
      setSaving(false);
    }
  }

  async function pdf() {
    setPDFBusy(true);
    try {
      const blob = await fsAPI.exportPDF(entry.path);
      await deliverFile(blob, entry.name.replace(/\.[^.]*$/, "") + ".pdf");
    } catch (failure) {
      setStatus({ message: errorMessage(failure), failed: true });
    } finally {
      setPDFBusy(false);
    }
  }

  const button = desktop ? { variant: "quiet", size: "icon", className: barButton } as const : { variant: "glass", size: "icon-lg" } as const;
  const cancel = () => { setDraft(undefined); setSaveError(""); };
  const tools = draft !== undefined ? <Button type="button" {...button} aria-label="保存" disabled={saving} onClick={() => void save()}>
      {saving ? <LoaderCircle aria-hidden="true" className="motion-safe:animate-spin" /> : <Check aria-hidden="true" />}
    </Button> : !deleted && loaded && <>
      {text && !text.truncated && !entry.readOnly && <Button type="button" {...button} aria-label="编辑"
        onClick={() => { setSearch(undefined); setSaveError(""); setDraft(text.text); }}><Pencil aria-hidden="true" /></Button>}
      {media && canDownload() && <Button type="button" {...button} aria-label="下载文件" onClick={() => download()}><ArrowDownToLine aria-hidden="true" /></Button>}
      <FileActions kind="system" desktop={desktop} trigger={actions} canShare={!text || canShare}
        search={text && { open: () => setSearch((current) => current ?? { query: "", index: 0 }), focus: () => queryInput.current?.focus({ preventScroll: true }) }}
        share={() => {
          if (!shareData || !canShare) void contents().then((blob) => shareFile(blob, entry.name)).catch(actionFailed);
          else void navigator.share(shareData).catch(() => undefined);
        }}
        copy={text && (() => void navigator.clipboard?.writeText(text.text).then(() => setStatus({ message: "已复制文字" }),
          () => setStatus({ message: "无法复制文字，可选中文本后复制。", failed: true })))}
        copyImage={loaded.kind === "image" ? () => void copyImage(contents()).then(() => setStatus({ message: "已复制到剪贴板" }), actionFailed) : undefined}
        save={loaded.kind === "image" || !canDownload() ? undefined : () => download()}
        pdf={text && pdfOffered ? { start: () => void pdf(), disabled: pdfBusy } : undefined}
        remove={fsCanChange(entry) ? () => setConfirm(true) : undefined} />
    </>;

  return <div className="flex min-h-0 flex-1 flex-col" data-testid="system-file"
    onKeyDown={(event) => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      event.preventDefault();
      if (search) setSearch(undefined);
      else if (draft === undefined) close();
    }}>
    {desktop ? <DesktopBar lead={lead} title={entry.name} close={close} closeRef={back} closeLabel="关闭文件" locked={draft !== undefined}>
      {draft !== undefined && <Button type="button" variant="quiet" className="h-9 rounded-full px-3 text-[14px]" disabled={saving} onClick={cancel}>取消</Button>}
      {tools}
    </DesktopBar> : <header className="grid shrink-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-3 px-4 py-3 pt-[var(--bar-inset)] md:px-6">
      {draft !== undefined ? <Button type="button" variant="glass" disabled={saving} onClick={cancel}>取消</Button>
        : <Button ref={back} type="button" variant="glass" size="icon-lg" aria-label={media ? "关闭" : "返回文件列表"} onClick={close}>
          {media ? <X aria-hidden="true" /> : <ChevronLeft aria-hidden="true" />}
        </Button>}
      <h1 title={entry.name} className={cn("min-w-0 truncate text-center text-base font-semibold", media && "sr-only")}>{entry.name}</h1>
      <div className="flex min-w-11 justify-end gap-1">{tools}</div>
    </header>}
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
      {status && <div className="mx-auto w-full max-w-3xl px-5 pb-2">{status.failed ? <Failure message={status.message} /> : <p role="status" className={cn("text-sm", muted)}>{status.message}</p>}</div>}
      {pdfBusy && <p role="status" className={cn("mx-auto w-full max-w-3xl px-5 pb-2 text-sm", muted)}>正在生成 PDF…</p>}
      {deleted ? <p role="status" className={cn("mx-auto mt-8 text-sm", muted)}>文件已删除。</p>
        : error ? <div className="mx-auto flex w-full max-w-3xl flex-col items-start gap-3 px-5 pt-8">
          <Failure message={error} />
          <Button type="button" variant="outline" onClick={() => setAttempt((value) => value + 1)}>重试</Button>
        </div>
        : !loaded ? <Opening />
        : draft !== undefined ? <div className="mx-auto flex min-h-0 w-full max-w-3xl flex-1 flex-col gap-2 px-4 pb-[calc(16px+var(--sprout-dock,0px))]">
          {saveError && <Failure message={saveError} />}
          <textarea aria-label={`${entry.name} 原文`} value={draft} disabled={saving} spellCheck={false} autoFocus
            onChange={(event) => setDraft(event.target.value)}
            className="min-h-0 flex-1 resize-none rounded-xl border border-black/10 bg-white p-3 font-mono text-[13px] leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-sky-700 dark:border-white/14 dark:bg-[#1f1f1f]" />
        </div>
        : text ? <FileText text={text.text} markdown={/^(md|markdown)$/.test(ext)} reading={reading} input={queryInput}
            search={search} setSearch={setSearch} closeSearch={() => { setSearch(undefined); actions.current?.focus({ preventScroll: true }); }}
            intro={text.truncated ? <p className={cn("text-sm italic", muted)}>文件较大，只显示前 4 MB。</p> : undefined} />
        : <div className="sprout-arrive min-h-0 flex-1 overflow-y-auto overscroll-contain p-3 pb-[calc(12px+var(--sprout-dock,0px))] sm:p-8 sm:pb-[calc(32px+var(--sprout-dock,0px))]">
          <div className="mx-auto max-w-3xl">
            {loaded.kind === "image" ? <img src={raw} alt={entry.name} className="mx-auto max-w-full rounded-xl object-contain" onError={() => setLoaded({ kind: "other" })} />
              : loaded.kind === "video" ? <video src={raw} aria-label={entry.name} controls playsInline preload="metadata" className="mx-auto w-full rounded-xl bg-black"
                onError={() => setError("无法在此浏览器播放该视频。可下载原文件。")} />
              : <p className={cn("text-sm", muted)}>无法预览这个文件。可下载后在设备上打开。</p>}
          </div>
        </div>}
    </div>
    {confirm && <ConfirmDelete entry={entry} close={() => setConfirm(false)} remove={async () => { await fsAPI.remove(entry.path, false); close(); }} />}
  </div>;
}
