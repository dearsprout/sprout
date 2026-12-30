import { useEffect, useSyncExternalStore } from "react";
import { APIError, api } from "@/client/api";
import type { Sticker } from "@/client/api";
import { errorMessage } from "@/client/format";

/** What a message sends and shows of a sticker. */
export type SentSticker = Pick<Sticker, "id" | "title" | "mediaType" | "width" | "height">;

/** The stickers the user and the assistant share, newest first (iOS `StickerState`). */
interface StickerState { stickers?: Sticker[]; adding: number; failure?: string }

export const stickerFiles = "image/png,image/jpeg,image/gif,image/webp";
const listeners = new Set<() => void>();
const asked = new Set<string>();
let state: StickerState = { adding: 0 };
let loading: Promise<void> | undefined;

function change(next: Partial<StickerState>) {
  state = { ...state, ...next };
  for (const listener of listeners) listener();
}

function put(sticker: Sticker) {
  const known = state.stickers ?? [];
  change({ stickers: known.some(({ id }) => id === sticker.id) ? known.map((item) => item.id === sticker.id ? sticker : item) : [sticker, ...known] });
}

export function loadStickers() {
  loading ??= api.stickers().then(({ stickers }) => change({ stickers, failure: undefined }), (problem: unknown) => change({ failure: errorMessage(problem) }))
    .finally(() => { loading = undefined; });
  return loading;
}

/** A sticker in the chat that the list does not have yet, as one the assistant has just made. Asked for once. */
export function expectSticker(id: string) {
  if (asked.has(id) || state.stickers?.some((item) => item.id === id)) return;
  asked.add(id);
  void loadStickers();
}

/** Adds pictures one after another. Throws the first failure after the others have been tried. */
export async function addStickers(files: File[]) {
  const failures: unknown[] = [];
  change({ adding: state.adding + files.length });
  for (const file of files) {
    try { put(await api.addSticker(file)); } catch (problem) { failures.push(problem); }
    change({ adding: state.adding - 1 });
  }
  if (failures.length) throw new Error(stickerFailure(failures[0]));
}

/** Adds a picture of the chat. */
export async function addPictureSticker(sessionId: string, artifactId: string) {
  try { put(await api.addPictureSticker({ sessionId, artifactId })); } catch (problem) { throw new Error(stickerFailure(problem)); }
}

export async function setStickerFavorite(id: string, favorite: boolean) {
  put(await api.changeSticker(id, { favorite }));
}

export async function deleteSticker(id: string) {
  await api.deleteSticker(id);
  change({ stickers: state.stickers?.filter((item) => item.id !== id) });
}

function stickerFailure(problem: unknown) {
  if (problem instanceof APIError) {
    if (problem.status === 413) return "图片太大，请选择 12 MB 以内的图片。";
    if (problem.status === 415 || problem.status === 400 || problem.status === 422) return "这张图片不能做成表情包，请换一张。";
  }
  return errorMessage(problem);
}

/** `reading`: the list is on screen, so titles that are still being written are read again. */
export function useStickers(reading = false) {
  const current = useSyncExternalStore((listener) => {
    listeners.add(listener);
    return () => { listeners.delete(listener); };
  }, () => state, () => state);
  const waiting = reading && Boolean(current.stickers?.some(({ describing }) => describing));
  useEffect(() => { if (reading) void loadStickers(); }, [reading]);
  useEffect(() => {
    if (!waiting) return;
    const timer = window.setInterval(() => void loadStickers(), 3000);
    return () => window.clearInterval(timer);
  }, [waiting]);
  return current;
}
