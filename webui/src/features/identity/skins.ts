import { useEffect, useSyncExternalStore } from "react";
import { APIError, api, streamSkins } from "@/client/api";
import type { Skin, SkinDirectory } from "@/client/api";
import { errorMessage } from "@/client/format";
import { hasMultiplexedStreams, notifySharedChange, refreshSharedState } from "@/client/live-transport";
import { applySkin } from "@/lib/skin-theme";
import type { BubbleSource, SkinDrawing, SkinFiles } from "@/lib/skin-theme";
import { cleanDrawing } from "./skin-drawing";

/**
 * Skins of the service and the switch between them, as iOS `SkinState`. This browser keeps the directory and every
 * file of the skins it has used, without an end date: a file's address contains the skin's fingerprint, so a changed
 * skin is a new download that replaces the old one.
 */
interface SkinState {
  directory?: SkinDirectory;
  /** The skin being fetched and applied after a choice here. */
  pendingID?: string;
  saving: boolean;
  failure?: string;
}

const directoryKey = "sprout.skins.v1";
const filesKey = "sprout.skins.files.v1.";
const memory = new Map<string, SkinFiles>();
const downloads = new Map<string, Promise<SkinFiles>>();
const listeners = new Set<() => void>();
let state: SkinState = { saving: false };

function change(next: Partial<SkinState>) {
  state = { ...state, ...next };
  for (const listener of listeners) listener();
}

function read<T>(key: string): T | undefined {
  try { return JSON.parse(localStorage.getItem(key) ?? "null") ?? undefined; } catch { return undefined; }
}

function write(key: string, value: unknown) {
  try { localStorage.setItem(key, JSON.stringify(value)); } catch { /* Kept for this page only when storage is full or off. */ }
}

const selectedSkin = (directory: SkinDirectory) => directory.skins?.find(({ id }) => id === directory.selection.skinId);

function kept(skin: Skin) {
  const files = memory.get(skin.id) ?? read<SkinFiles>(filesKey + skin.id);
  if (files?.fingerprint !== skin.fingerprint) return undefined;
  memory.set(skin.id, files);
  return files;
}

async function file(url: string) {
  const response = await fetch(url);
  if (!response.ok) throw new Error("皮肤文件暂时无法读取。");
  return response;
}

async function dataURL(url: string) {
  const blob = await (await file(url)).blob();
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result as string);
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
}

/** Every file of a skin, from this browser or the service. A skin is never drawn from half of its files. */
function download(skin: Skin): Promise<SkinFiles> {
  const have = kept(skin);
  if (have) return Promise.resolve(have);
  const key = `${skin.id}/${skin.fingerprint}`;
  let work = downloads.get(key);
  if (!work) {
    work = (async () => {
      const icons: Record<string, SkinDrawing> = {};
      const images: Record<string, string> = {};
      const pictures = [skin.bubble?.light.image, skin.bubble?.dark.image].filter((path) => path !== undefined);
      await Promise.all([
        ...Object.entries(skin.icons ?? {}).map(async ([name, { svg }]) => { icons[name] = cleanDrawing(await (await file(svg)).text()); }),
        ...pictures.map(async (path) => { images[path] = await dataURL(path); }),
      ]);
      const files = { fingerprint: skin.fingerprint, icons, images };
      memory.set(skin.id, files);
      write(filesKey + skin.id, files);
      return files;
    })();
    downloads.set(key, work);
    void work.catch(() => undefined).then(() => downloads.delete(key));
  }
  return work;
}

/** Drops the files of skins the service no longer has. */
function forgetOthers(directory: SkinDirectory) {
  try {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith(filesKey) && !directory.skins?.some(({ id }) => key === filesKey + id)) localStorage.removeItem(key);
    }
  } catch { /* Nothing is kept without storage. */ }
}

function draw(directory: SkinDirectory, files?: SkinFiles) {
  applySkin(selectedSkin(directory), files, directory.selection.bubbleSource as BubbleSource);
}

// The latest read or saved choice wins, not the higher revision: a reset or reinstalled service counts from the start again.
let latest = 0;

async function accept(next: SkinDirectory, request: number) {
  if (request !== latest) return;
  const skin = selectedSkin(next);
  // A failed download keeps the skin that is drawn now; the next event or connection tries again.
  const files = skin && await download(skin);
  if (request !== latest) return;
  change({ directory: next });
  draw(next, files);
  write(directoryKey, next);
  forgetOthers(next);
}

async function refresh() {
  const request = ++latest;
  await accept(await api.skins(), request);
}

async function save(input: { skinId?: string; bubbleSource?: BubbleSource }) {
  const { directory } = state;
  if (state.saving || !directory) return;
  const skin = input.skinId === undefined ? undefined : directory.skins?.find(({ id }) => id === input.skinId);
  if (input.skinId !== undefined && !skin) { change({ failure: "这套皮肤已经不在了。" }); return; }
  change({ saving: true, pendingID: skin?.id, failure: undefined });
  try {
    // First the files: a skin that cannot be fetched is not selected for the other devices either.
    if (skin) await download(skin);
    const saved = await api.selectSkin({ revision: directory.revision, ...input });
    await accept(saved, ++latest);
    if (!hasMultiplexedStreams()) notifySharedChange("skins");
  } catch (failure) {
    if (failure instanceof APIError && failure.status === 409) {
      await refresh().catch(() => undefined);
      change({ failure: "皮肤已在别处更换，请重新选择。" });
    } else change({ failure: errorMessage(failure) });
  } finally {
    change({ saving: false, pendingID: undefined });
  }
}

/** Switching to another skin also makes the bubbles follow it. */
export async function chooseSkin(skinId: string) {
  if (skinId !== state.directory?.selection.skinId) await save({ skinId });
}

export async function chooseBubbleSource(bubbleSource: BubbleSource) {
  if (bubbleSource !== state.directory?.selection.bubbleSource) await save({ bubbleSource });
}

/** Goes back to the skin and bubble source used before (the card in the chat). */
export async function revertSkin(skinId: string, bubbleSource: BubbleSource) {
  if (!state.directory) await refresh().catch(() => undefined);
  await save({ skinId, bubbleSource });
}

export const refreshSkins = () => refresh().catch(() => undefined);

export function useSkins() {
  return useSyncExternalStore((listener) => {
    listeners.add(listener);
    return () => { listeners.delete(listener); };
  }, () => state, () => state);
}

/** Follows changes from any device while the page is connected. */
export function useSkinSync(paused: boolean) {
  useEffect(() => {
    if (paused) return;
    const again = () => { void refreshSkins(); };
    if (hasMultiplexedStreams()) return streamSkins((revision) => { if (revision !== state.directory?.revision) again(); }, again);
    again();
    return refreshSharedState("skins", again);
  }, [paused]);
}

// Drawn with what this browser kept, before the first request.
if (typeof localStorage !== "undefined") {
  const directory = read<SkinDirectory>(directoryKey);
  const skin = directory && selectedSkin(directory);
  const files = skin && kept(skin);
  if (directory && files) {
    state = { ...state, directory };
    draw(directory, files);
  }
}
