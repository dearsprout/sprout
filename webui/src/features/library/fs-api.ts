import { APIError, ConnectionError } from "@/client/api";

/** The instance's file root (docs/tech/api/filesystem.md, sprout.fs.v1). */
export interface FsEntry {
  name: string;
  path: string;
  kind: "file" | "directory" | "other";
  size: number;
  modifiedAtMs: number;
  readOnly: boolean;
  version?: string;
  error?: string;
}

export interface FsPage { path?: string; entries: FsEntry[]; nextCursor?: string }

export interface FsRead {
  path: string;
  offset: number;
  len: number;
  eof: boolean;
  dataBase64: string;
  text?: string;
  version?: string;
  error?: string;
}

export interface FsEvent { id: string; seq: number; type: string; path?: string; operation?: string; refreshRequired?: boolean }

const base = "/api/v1/fs";
export const fsReadLimit = 4 * 1024 * 1024;
export const fsUploadLimit = 32 * 1024 * 1024;

const messages: Record<string, string> = {
  invalid_params: "名称或路径无效。",
  forbidden: "这个位置不允许此操作。",
  not_found: "文件不存在或已被删除。",
  already_exists: "已有同名文件，或文件已在别处更新。",
  too_large: "文件过大，超过服务允许的大小。",
  unsupported_format: "不支持这种文件格式。",
  busy: "文件服务繁忙，请稍后重试。",
  unavailable: "此功能暂不可用。",
  internal_error: "文件操作失败，请重试。",
};

async function send(url: string, init?: RequestInit) {
  let response: Response;
  try {
    response = await fetch(url, { cache: "no-store", ...init });
  } catch (error) {
    if (init?.signal?.aborted) throw error;
    throw new ConnectionError("无法连接 Sprout 服务。", { cause: error });
  }
  if (!response.ok) {
    const body: { code?: string; error?: string } | null = await response.json().catch(() => null);
    const code = body?.code;
    throw new APIError((code && messages[code]) || body?.error || `请求失败（${response.status}）`, response.status, code, body !== null,
      response.headers.get("Retry-After") ?? undefined);
  }
  return response;
}

async function call<T>(operation: string, body: object, signal?: AbortSignal): Promise<T> {
  const response = await send(`${base}/${operation}`, {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), signal,
  });
  return response.json();
}

export function fsURL(route: "raw" | "thumbnail", path: string) {
  return `${base}/${route}/${path.split("/").map(encodeURIComponent).join("/")}`;
}

export function fsExtension(name: string) {
  const dot = name.lastIndexOf(".");
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : "";
}

export function fsParent(path: string) {
  const slash = path.lastIndexOf("/");
  return slash < 0 ? "" : path.slice(0, slash);
}

/** The three persona documents at the root: the service refuses to move or delete them. */
export function fsIsPersona(entry: FsEntry) {
  return ["IDENTITY.md", "SOUL.md", "MEMORY.md"].includes(entry.path);
}

export function fsCanChange(entry: FsEntry) {
  return !entry.readOnly && !fsIsPersona(entry);
}

export function fsBytes(read: FsRead) {
  const binary = atob(read.dataBase64);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index++) bytes[index] = binary.charCodeAt(index);
  return bytes;
}

export const fsAPI = {
  list: (path: string, cursor?: string, signal?: AbortSignal) => call<FsPage>("list", { path, limit: 500, cursor }, signal),
  /** All children page by page, up to `cap` entries; `nextCursor` stays when there are more. */
  async listAll(path: string, signal?: AbortSignal, cap = 5000) {
    const page = await fsAPI.list(path, undefined, signal);
    while (page.nextCursor && page.entries.length < cap) {
      const next = await fsAPI.list(path, page.nextCursor, signal);
      page.entries.push(...next.entries);
      page.nextCursor = next.nextCursor;
    }
    return page;
  },
  stat: (path: string, signal?: AbortSignal) => call<FsEntry>("stat", { path }, signal),
  read: (path: string, len = fsReadLimit, signal?: AbortSignal) => call<FsRead>("read", { path, offset: 0, len }, signal),
  /** Replaces a text file. Persona documents need the `version` from stat/read. */
  write: (path: string, text: string, version?: string) =>
    call<{ path: string; version?: string }>("write", { path, text, overwrite: true, ...(version ? { version } : {}) }),
  rename: (source: string, destination: string) => call<{ destination: string }>("rename", { source, destination }),
  /** Physical delete: the service keeps no trash. */
  remove: (path: string, recursive: boolean) => call<{ deleted: boolean }>("delete", { path, recursive }),
  capabilities: async (signal?: AbortSignal) => (await send(`${base}/capabilities`, { signal })).json() as Promise<{ pdf?: boolean }>,
  async exportPDF(path: string, signal?: AbortSignal) {
    const response = await send(`${base}/export`, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ path, format: "pdf" }), signal,
    });
    const blob = await response.blob();
    if (!response.headers.get("Content-Type")?.startsWith("application/pdf")) throw new APIError("无法生成 PDF。", 502);
    return blob;
  },
  /** Single synchronous upload. Retrying with the same `localIdentifier` replays the stored receipt. */
  async upload(file: Blob, filename: string, path: string, localIdentifier: string) {
    const form = new FormData();
    form.append("pipeline", "workspace");
    form.append("localIdentifier", localIdentifier);
    form.append("path", path);
    form.append("file", file, filename);
    return (await send(`${base}/upload`, { method: "POST", body: form })).json() as Promise<{ path: string; status: string }>;
  },
};

/**
 * Live changes under one path. A reconnect keeps the last cursor so the service can ask for a re-read; `change()`
 * without an event means "re-read, something may have been missed".
 */
export function watchFs(path: string, change: (event?: FsEvent) => void) {
  let closed = false;
  let source: EventSource | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let cursor: string | undefined;
  const retry = () => {
    source?.close();
    source = undefined;
    if (!closed) timer = setTimeout(() => void connect(), 3000);
  };
  async function connect() {
    try {
      const subscription = await call<{ connId: string; eventCursor: string }>("subscribe",
        { add: [path || "."], remove: [], reset: false });
      if (closed) return;
      const resumed = cursor !== undefined;
      cursor ??= subscription.eventCursor;
      if (resumed) change();
      const next = new EventSource(`${base}/subscribe?${new URLSearchParams({ connId: subscription.connId, afterSeq: cursor })}`);
      source = next;
      const receive = (message: Event) => {
        try {
          const event: FsEvent = JSON.parse((message as MessageEvent<string>).data);
          if (typeof event.id === "string") cursor = event.id;
          change(event);
        } catch {
          change();
        }
      };
      next.addEventListener("fs.updated", receive);
      // The browser resumes by itself; a closed stream (an expired subscription, a restarted service) subscribes again.
      next.onerror = () => { if (next.readyState === EventSource.CLOSED) retry(); };
    } catch {
      retry();
    }
  }
  void connect();
  return () => {
    closed = true;
    clearTimeout(timer);
    source?.close();
  };
}

export function fsSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${Math.round(kb)} KB`;
  const mb = kb / 1024;
  if (mb < 1024) return mb < 10 ? `${mb.toFixed(1)} MB` : `${Math.round(mb)} MB`;
  return `${(mb / 1024).toFixed(1)} GB`;
}

export function fsSubtitle(entry: FsEntry) {
  const ext = fsExtension(entry.name);
  return `${ext ? ext.toUpperCase() : "文件"} · ${fsSize(entry.size)}`;
}

export const fsImages = new Set(["png", "jpg", "jpeg", "gif", "webp", "bmp", "avif", "svg"]);
export const fsVideos = new Set(["mp4", "mov", "m4v", "webm"]);
/** Formats the service can thumbnail (video needs ffmpeg on the service host). */
export const fsThumbnails = new Set(["png", "jpg", "jpeg", "gif", "webp", "mp4"]);
/** Shown as downloads even when their bytes happen to be valid UTF-8. */
export const fsBinaries = new Set(["pdf", "zip", "gz", "tar", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "key", "pages",
  "numbers", "rtf", "sqlite", "db", "bin", "mp3", "m4a", "wav", "aac"]);
