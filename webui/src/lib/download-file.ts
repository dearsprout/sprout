/**
 * Whether the browser can keep a file without leaving the page. iPhone and iPad open it in place of the app instead;
 * their share sheet saves it, so there only 分享 is offered.
 */
export function canDownload() {
  const { userAgent, platform, maxTouchPoints } = navigator;
  const apple = /iPhone|iPad|iPod/u.test(userAgent) || platform === "MacIntel" && maxTouchPoints > 1;
  return !apple || typeof navigator.canShare !== "function";
}

export function downloadFile(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.append(link);
  try {
    link.click();
  } finally {
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
  }
}

/** A share that did not open, with the text to show. */
export class ShareFailure extends Error {}

/** 分享: the system share sheet with the file where the browser offers one; otherwise the file is saved. */
export async function shareFile(blob: Blob, name: string) {
  const file = new File([blob], name, { type: blob.type });
  if (navigator.canShare?.({ files: [file] })) {
    try {
      await navigator.share({ files: [file] });
      return;
    } catch (failure) {
      if (failure instanceof DOMException && failure.name === "AbortError") return;
      // The tap is too long ago when the file took a while to arrive.
      if (!canDownload()) throw new ShareFailure("文件已准备好，请再点一次分享。");
    }
  }
  if (!canDownload()) throw new ShareFailure("此设备无法分享这种文件。");
  downloadFile(blob, name);
}

/** Hands over a file the page has just made: saved where the browser can, shared elsewhere. */
export function deliverFile(blob: Blob, name: string) {
  if (!canDownload()) return shareFile(blob, name);
  downloadFile(blob, name);
  return Promise.resolve();
}
