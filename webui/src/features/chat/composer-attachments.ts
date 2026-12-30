import { useEffect, useRef, useState } from "react";
import { APIError, api, newRequestID } from "@/client/api";
import type { UploadCapabilities } from "@/client/api";

/** One picture or video in the composer's tray, from the moment it is chosen until it is sent or removed. */
export type ComposerAttachment = {
  id: string;
  video: boolean;
  name: string;
  /** The bytes to upload, once they are encoded and checked. */
  file?: File;
  thumbnail?: File;
  /** A small local picture for the tray and the message on its way. */
  preview?: string;
  /** A video's upright size and its length in seconds, as far as the browser can tell. */
  size?: { width: number; height: number };
  duration?: number;
  /** Set once the service holds the attachment. */
  uploadID?: string;
  /** The upload failed; the tile offers a retry under the same request ID. */
  failed?: boolean;
  /** A message has named this upload, so removing the tile must not delete it. */
  sent?: boolean;
};

/** Local pictures of attachments sent from this page, by artifact: they stand in while the stored picture loads. */
export const sentPictures = new Map<string, string>();

export function sameAttachments(left: readonly ComposerAttachment[] = [], right: readonly ComposerAttachment[] = []) {
  return left.length === right.length && left.every((item, index) => item.id === right[index].id);
}

const previewSide = 440;
// Safari refuses canvases above 16.7 megapixels.
const maxPixels = 16_000_000;

function draw(source: CanvasImageSource, width: number, height: number, scale: number) {
  const canvas = document.createElement("canvas");
  canvas.width = Math.max(1, Math.round(width * scale));
  canvas.height = Math.max(1, Math.round(height * scale));
  const paint = canvas.getContext("2d");
  if (!paint) throw new Error("无法读取图片。");
  paint.fillStyle = "#fff";
  paint.fillRect(0, 0, canvas.width, canvas.height);
  paint.drawImage(source, 0, 0, canvas.width, canvas.height);
  return canvas;
}

function encode(canvas: HTMLCanvasElement, type: "image/jpeg" | "image/png") {
  return new Promise<Blob>((resolve, reject) => {
    canvas.toBlob((blob) => { if (blob) resolve(blob); else reject(new Error("无法读取图片。")); }, type, 0.9);
  });
}

function smallScale(width: number, height: number, side: number) {
  return Math.min(1, side / Math.min(width, height));
}

/** Upright JPEG without the original's metadata, as iOS sends it, and a small preview. */
async function preparePicture(source: File, maxBytes: number) {
  const url = URL.createObjectURL(source);
  try {
    const image = new Image();
    image.src = url;
    await image.decode().catch(() => { throw new Error("无法读取这张图片。"); });
    const { naturalWidth: width, naturalHeight: height } = image;
    if (!width || !height) throw new Error("无法读取这张图片。");
    const blob = await encode(draw(image, width, height, Math.min(1, Math.sqrt(maxPixels / (width * height)))), "image/jpeg");
    if (blob.size > maxBytes) throw new Error("图片超过服务允许的大小，请选择较小的图片。");
    const preview = await encode(draw(image, width, height, smallScale(width, height, previewSide)), "image/jpeg");
    return { file: new File([blob], "image.jpg", { type: "image/jpeg" }), preview: URL.createObjectURL(preview) };
  } finally {
    URL.revokeObjectURL(url);
  }
}

async function prepareVideo(source: File, maxBytes: number) {
  if (!/\.mp4$/i.test(source.name)) throw new Error("请选择 MP4 视频。");
  if (!source.size || source.size > maxBytes) throw new Error("视频超过服务允许的大小。");
  const cover = await videoCover(source).catch(() => undefined);
  const poster = cover?.poster;
  return {
    file: new File([source], source.name, { type: "video/mp4" }),
    thumbnail: poster && new File([poster], "poster.png", { type: "image/png" }),
    preview: poster && URL.createObjectURL(poster),
    size: cover?.size,
    duration: cover?.duration,
  };
}

/** The first frame, size and length. A browser that does not decode it in time leaves the video without a picture. */
async function videoCover(source: File) {
  const url = URL.createObjectURL(source);
  const video = document.createElement("video");
  try {
    video.muted = true;
    video.playsInline = true;
    video.preload = "auto";
    await new Promise<void>((resolve, reject) => {
      const timer = window.setTimeout(() => reject(new Error("timeout")), 4000);
      const settle = (done: () => void) => () => { window.clearTimeout(timer); done(); };
      video.addEventListener("loadedmetadata", () => { video.currentTime = Math.min(0.1, (video.duration || 0) / 2); }, { once: true });
      video.addEventListener("seeked", settle(resolve), { once: true });
      video.addEventListener("error", settle(() => reject(new Error("unreadable"))), { once: true });
      video.src = url;
      video.load();
    });
    const { videoWidth: width, videoHeight: height } = video;
    if (!width || !height) return undefined;
    const picture = (side: number) => encode(draw(video, width, height, Math.min(1, side / Math.max(width, height))), "image/png");
    // The service takes covers up to 1 MiB.
    const large = await picture(720);
    const poster = large.size > 1 << 20 ? await picture(384) : large;
    return { poster, size: { width, height }, duration: Number.isFinite(video.duration) ? video.duration : undefined };
  } finally {
    video.removeAttribute("src");
    video.load();
    URL.revokeObjectURL(url);
  }
}

/** The service stores two uploads at a time and answers 503 to more; those wait their turn, as on iOS. */
async function upload(item: ComposerAttachment, signal?: AbortSignal) {
  if (!item.file) throw new Error("附件没有上传成功。");
  for (let attempt = 0; ; attempt++) {
    try {
      return (await api.upload({ requestId: item.id, file: item.file, thumbnail: item.thumbnail }, signal)).id;
    } catch (failure) {
      if (!(failure instanceof APIError) || failure.status !== 503 || attempt >= 30) throw failure;
      await new Promise((resolve) => window.setTimeout(resolve, 1000));
      signal?.throwIfAborted();
    }
  }
}

function uploadFailure(failure: unknown) {
  switch (failure instanceof APIError ? failure.status : 0) {
    case 413: return "附件超过服务允许的大小。";
    case 415: return "服务不支持这种附件格式。";
    case 503: return "服务正忙，附件没有上传成功。轻点附件重试。";
    default: return "附件没有上传成功。轻点附件重试。";
  }
}

/** Sends a message with its uploads. Uploads that expired in the meantime are stored again first. */
export async function sendWithAttachments<T>(items: readonly ComposerAttachment[] | undefined, send: (uploads?: string[]) => Promise<T>) {
  if (!items?.length) return send();
  try {
    return await send(items.map((item) => item.uploadID ?? ""));
  } catch (failure) {
    if (!(failure instanceof APIError) || failure.code !== "upload_not_found") throw failure;
    return send(await Promise.all(items.map((item) => upload(item))));
  }
}

function allowedBytes(capabilities?: UploadCapabilities) {
  const kinds = capabilities?.available ? capabilities.kinds : undefined;
  return {
    imageBytes: kinds?.image?.mediaTypes.includes("image/jpeg") ? kinds.image.maxBytes : 0,
    videoBytes: kinds?.video?.mediaTypes.includes("video/mp4") ? kinds.video.maxBytes : 0,
  };
}

/** The composer's tray (iOS `ComposerAttachments`). It belongs to the chat it was filled in. */
export function useComposerAttachments(enabled: boolean, notify: (message: string) => void) {
  const [capabilities, setCapabilities] = useState<UploadCapabilities>();
  const [items, setItems] = useState<readonly ComposerAttachment[]>([]);
  const latest = useRef(items);
  const asked = useRef<Promise<UploadCapabilities | undefined>>(undefined);
  const active = useRef(new Map<string, AbortController>());

  function change(next: readonly ComposerAttachment[]) {
    latest.current = next;
    setItems(next);
  }
  function patch(id: string, values: Partial<ComposerAttachment>) {
    change(latest.current.map((item) => item.id === id ? { ...item, ...values } : item));
  }

  function refresh() {
    // Without an answer the add panel still offers text files, and the next opening asks again.
    asked.current = api.uploadCapabilities().then((answer) => { setCapabilities(answer); return answer; }).catch(() => undefined);
    return asked.current;
  }
  useEffect(() => { if (enabled) void refresh(); }, [enabled]);

  useEffect(() => {
    const running = active.current;
    return () => {
      running.forEach((controller) => controller.abort());
      running.clear();
      for (const item of latest.current) release(item);
      latest.current = [];
    };
  }, []);

  function release(item: ComposerAttachment) {
    if (item.sent) return;
    // An unsent upload also expires on its own.
    if (item.uploadID) void api.deleteUpload(item.uploadID).catch(() => undefined);
    if (item.preview) URL.revokeObjectURL(item.preview);
  }

  const { imageBytes, videoBytes } = allowedBytes(capabilities);
  const limit = Math.max(1, capabilities?.maxAttachmentsPerMessage ?? 10);

  async function stage(id: string, controller: AbortController) {
    const item = latest.current.find((candidate) => candidate.id === id);
    if (!item?.file) return;
    patch(id, { failed: false, uploadID: undefined });
    try {
      const uploadID = await upload(item, controller.signal);
      if (controller.signal.aborted) void api.deleteUpload(uploadID).catch(() => undefined);
      else patch(id, { uploadID });
    } catch (failure) {
      if (controller.signal.aborted) return;
      patch(id, { failed: true });
      notify(uploadFailure(failure));
    } finally {
      if (active.current.get(id) === controller) active.current.delete(id);
    }
  }

  function begin(id: string) {
    active.current.get(id)?.abort();
    const controller = new AbortController();
    active.current.set(id, controller);
    return controller;
  }

  async function add(source: File, video: boolean) {
    const item: ComposerAttachment = { id: newRequestID(), video, name: source.name };
    const controller = begin(item.id);
    change([...latest.current, item]);
    try {
      // Files dropped on the Mac client's floating button can arrive before the service has said what it takes.
      const answer = capabilities ?? await asked.current ?? await refresh();
      if (!answer) throw new Error("附件没有上传成功，请检查服务连接后再试。");
      const { imageBytes, videoBytes } = allowedBytes(answer);
      const prepared = await (video ? prepareVideo(source, videoBytes) : preparePicture(source, imageBytes));
      if (controller.signal.aborted) {
        if (prepared.preview) URL.revokeObjectURL(prepared.preview);
        return;
      }
      patch(item.id, prepared);
    } catch (failure) {
      if (controller.signal.aborted) return;
      active.current.delete(item.id);
      change(latest.current.filter((candidate) => candidate.id !== item.id));
      notify(failure instanceof Error ? failure.message : "无法读取该文件。");
      return;
    }
    await stage(item.id, controller);
  }

  return {
    items,
    refresh,
    canAddImage: imageBytes > 0,
    canAddVideo: videoBytes > 0,
    slots: Math.max(0, limit - items.length),
    modelMissesPictures: capabilities?.modelReceivesImages === false && items.some((item) => !item.video),
    /** Every item is stored by the service, so the message can go. */
    ready: items.every((item) => item.uploadID),
    add(files: readonly File[], video: boolean) {
      const free = Math.max(0, limit - latest.current.length);
      if (files.length > free) notify(`一条消息最多添加 ${limit} 个附件。`);
      for (const file of files.slice(0, free)) void add(file, video);
    },
    retry(id: string) {
      if (latest.current.some((item) => item.id === id && item.failed)) void stage(id, begin(id));
    },
    remove(id: string) {
      active.current.get(id)?.abort();
      active.current.delete(id);
      latest.current.filter((item) => item.id === id).forEach(release);
      change(latest.current.filter((item) => item.id !== id));
    },
    /** Empties the tray into a message. */
    take() {
      const taken = latest.current.map((item) => ({ ...item, sent: true }));
      if (taken.length) change([]);
      return taken.length ? taken : undefined;
    },
    /** Puts a message's attachments back after it was not accepted. */
    restore(taken: readonly ComposerAttachment[] = []) {
      if (!latest.current.length && taken.length) change(taken);
    },
    isEmpty: () => !latest.current.length,
  };
}
