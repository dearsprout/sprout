import type { FeedPost } from "@/client/api";
import { term } from "../../lib/skin-theme.ts";

export type FeedTailResult = { kind: "busy" } | { kind: "done"; units: number; reason: string };

/** Progress kept across Wire v2 reconnects of one batch: the last committed sequence and the units already shown. */
export type FeedWireCursor = { afterSeq: number; received: Set<string> };

const maxLine = 65536;
/** The service saves up to four cards a batch today; the bound only stops a runaway stream. */
const maxV2Units = 32;

/** Reads NDJSON lines until `line` returns a result. Returns undefined when the body ends first. */
async function readLines<T>(response: Response, line: (value: string) => T | undefined, idleMs?: number): Promise<T | undefined> {
  if (!response.body || response.headers.get("Content-Type")?.split(";")[0].trim() !== "application/x-ndjson") {
    throw new Error(`${term.feed}续读响应格式无效。`);
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  let buffer = "";
  try {
    for (;;) {
      const { value, done } = idleMs ? await readWithin(reader, idleMs) : await reader.read();
      buffer += decoder.decode(value, { stream: !done });
      let end: number;
      while ((end = buffer.indexOf("\n")) !== -1) {
        if (end > maxLine) throw new Error(`${term.feed}续读记录过长。`);
        const text = buffer.slice(0, end);
        buffer = buffer.slice(end + 1);
        if (text.trim()) {
          const result = line(text);
          if (result !== undefined) return result;
        }
      }
      if (buffer.length > maxLine) throw new Error(`${term.feed}续读记录过长。`);
      if (done) {
        if (buffer.trim()) return line(buffer);
        return undefined;
      }
    }
  } finally {
    await reader.cancel().catch(() => undefined);
    reader.releaseLock();
  }
}

/** One read that fails when the stream stays silent (no card and no heartbeat) for `ms`. */
async function readWithin(reader: ReadableStreamDefaultReader<Uint8Array>, ms: number) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    return await Promise.race([
      reader.read(),
      new Promise<never>((_, reject) => { timer = setTimeout(() => reject(new Error(`${term.feed}续读连接无响应。`)), ms); }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

function validUnit(post: FeedPost | undefined): post is FeedPost {
  return Boolean(post && typeof post.id === "string" && post.id
    && (post.temporary === undefined || typeof post.temporary === "boolean")
    && typeof post.title === "string" && typeof post.body === "string" && typeof post.publishedAt === "string"
    && (post.reaction === undefined || post.reaction === null || ["like", "love", "dislike"].includes(post.reaction)));
}

type V2Frame = { seq?: unknown; unit?: FeedPost; done?: unknown; units?: unknown; reason?: unknown; status?: unknown } | null;

/**
 * Wire v2 stream (`GET /feed/wire/batches/{id}/stream?afterSeq=N`). Frames carrying `seq` are committed progress;
 * the opening and heartbeat frames have none and are skipped. Units at or below `cursor.afterSeq` were already
 * read, so a reconnect never shows a card twice. Returns undefined when the stream ends before `done`, so the
 * caller reconnects from `cursor.afterSeq`.
 */
export async function readFeedWireV2(response: Response, cursor: FeedWireCursor, receive: (post: FeedPost) => void,
  idleMs = 45_000): Promise<FeedTailResult | undefined> {
  return readLines<FeedTailResult>(response, (value) => {
    const frame = JSON.parse(value) as V2Frame;
    if (!frame || typeof frame !== "object") throw new Error(`收到无效的${term.feed}续读记录。`);
    const seq = frame.seq;
    if (seq !== undefined && (typeof seq !== "number" || !Number.isSafeInteger(seq) || seq < 0)) throw new Error(`收到无效的${term.feed}续读序号。`);
    if (frame.unit !== undefined) {
      if (seq === undefined || !validUnit(frame.unit)) throw new Error(`收到无效的${term.feed}续读记录。`);
      if (seq <= cursor.afterSeq) return;
      cursor.afterSeq = seq;
      if (!cursor.received.has(frame.unit.id)) {
        if (cursor.received.size >= maxV2Units) throw new Error(`${term.feed}续读数量超出范围。`);
        cursor.received.add(frame.unit.id);
        receive(frame.unit);
      }
      return;
    }
    if (typeof seq === "number" && seq > cursor.afterSeq) cursor.afterSeq = seq;
    if (frame.done === true) {
      const units = typeof frame.units === "number" && Number.isSafeInteger(frame.units) && frame.units >= 0 ? frame.units : cursor.received.size;
      return { kind: "done", units, reason: typeof frame.reason === "string" ? frame.reason : "complete" };
    }
    if (frame.status === "busy" && cursor.received.size === 0) return { kind: "busy" };
  }, idleMs);
}

/** Status words that end a v2 batch handle before any stream is read. */
export function wireBatchBusy(status: string | undefined) {
  return status === "busy";
}

/** A handle the service already settled: its stream only replays saved cards. */
export function wireBatchSettled(status: string | undefined) {
  return status === "finished" || status === "done" || status === "complete" || status === "settled";
}

/** The footer notice for a finished batch, worded like iOS. Undefined keeps the footer quiet. */
export function wireNotice(result: Extract<FeedTailResult, { kind: "done" }>) {
  switch (result.reason) {
    case "source_unavailable": return "暂时没有可用来源。";
    case "failed": return `这轮${term.feed}生成失败。`;
    case "interrupted": case "queue_timeout": case "model_timeout": case "budget_exhausted":
      return result.units === 0 ? "本轮加载已中断。" : `本轮加载中断，已保留收到的${term.feed}。`;
    case "cancelled": return result.units === 0 ? "本轮加载已取消。" : `本轮加载已取消，已保留收到的${term.feed}。`;
    default: return result.units === 0 ? `本轮没有更多${term.feed}。` : undefined;
  }
}
