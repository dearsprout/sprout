import type { BrowserRun } from "@/client/api";

export const browserStreamProtocol = "sprout.browser.v1";

const inputModes = ["text", "search", "email", "url", "tel", "numeric", "decimal"] as const;
const enterKeyHints = ["enter", "done", "go", "next", "previous", "search", "send"] as const;
type InputMode = (typeof inputModes)[number];
export type StreamFocus = { id: string; inputMode: InputMode; enterKeyHint?: (typeof enterKeyHints)[number] };
export type StreamEditable = Pick<StreamFocus, "inputMode"> & { x: number; y: number; width: number; height: number };

export type StreamFrameHeader = {
  version: 1;
  seq: number;
  frameId: string;
  tabId: string;
  width: number;
  height: number;
  revision: number;
  interactive: boolean;
  editables?: StreamEditable[];
};

export type StreamPicture = { url: string; connectionID: number; header: StreamFrameHeader };

export function readStreamFrame(buffer: ArrayBuffer): { header: StreamFrameHeader; image: Blob } | undefined {
  if (buffer.byteLength < 8 || buffer.byteLength > 12 * 1024 * 1024) return;
  const length = new DataView(buffer).getUint32(0);
  if (!length || length > 4096 || length > buffer.byteLength - 8) return;
  try {
    const header = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(new Uint8Array(buffer, 4, length))) as Partial<StreamFrameHeader>;
    if (header?.version !== 1 || typeof header.interactive !== "boolean" || !isNumber(header.seq) || !isNumber(header.revision)
      || !isIdentifier(header.frameId) || !isIdentifier(header.tabId)
      || !isDimension(header.width) || !isDimension(header.height)) return;
    const image = new Uint8Array(buffer, 4 + length);
    if (image[0] !== 0xff || image[1] !== 0xd8) return;
    const { width, height } = header;
    const editables = header.interactive && Array.isArray(header.editables)
      ? header.editables.slice(0, 16).filter((rect) => isEditableRect(rect, width, height)) : undefined;
    return { header: { ...header, editables } as StreamFrameHeader, image: new Blob([image], { type: "image/jpeg" }) };
  } catch {
    return undefined;
  }
}

function oneOf<T extends string>(value: unknown, values: readonly T[]): value is T {
  return typeof value === "string" && values.some((item) => item === value);
}

function isEditableRect(value: unknown, width: number, height: number): value is StreamEditable {
  if (!value || typeof value !== "object") return false;
  const rect = value as Partial<StreamEditable>;
  return isNumber(rect.x) && isNumber(rect.y) && isDimension(rect.width) && isDimension(rect.height)
    && rect.x + rect.width <= width && rect.y + rect.height <= height && oneOf(rect.inputMode, inputModes);
}

export function readStreamFocus(value: unknown): StreamFocus | undefined {
  if (!value || typeof value !== "object") return;
  const { id, inputMode, enterKeyHint } = value as Partial<StreamFocus>;
  if (!isIdentifier(id) || !oneOf(inputMode, inputModes)) return;
  return { id, inputMode, enterKeyHint: oneOf(enterKeyHint, enterKeyHints) ? enterKeyHint : undefined };
}

export function editableAt(header: StreamFrameHeader, x: number, y: number) {
  return header.editables?.find((rect) => x >= rect.x && y >= rect.y && x < rect.x + rect.width && y < rect.y + rect.height);
}

/** Header sizes are page pixels; a narrow window sends a sharper picture, a whole multiple of them. */
export function fitsHeader(pixelWidth: number, pixelHeight: number, header: { width: number; height: number }) {
  const ratio = pixelWidth / header.width;
  return (ratio === 1 || ratio === 2 || ratio === 3) && pixelHeight === header.height * ratio;
}

export function contentPoint(width: number, height: number, bounds: Pick<DOMRect, "left" | "top" | "width" | "height">, clientX: number, clientY: number) {
  const scale = Math.min(bounds.width / width, bounds.height / height);
  if (!(scale > 0 && Number.isFinite(scale))) return;
  const x = Math.floor((clientX - bounds.left - (bounds.width - width * scale) / 2) / scale);
  const y = Math.floor((clientY - bounds.top - (bounds.height - height * scale) / 2) / scale);
  if (x >= 0 && y >= 0 && x < width && y < height) return { x, y, scale };
}

export function matchesStreamRun(value: unknown, sessionID: string, runID: string): value is BrowserRun {
  if (!value || typeof value !== "object") return false;
  const run = value as Partial<BrowserRun>;
  return run.sessionId === sessionID && run.id === runID && isNumber(run.revision) && Array.isArray(run.allowedActions)
    && (run.controller === "user" || run.controller === "assistant" || run.controller === "none");
}

function isNumber(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function isDimension(value: unknown): value is number {
  return isNumber(value) && value > 0 && value <= 4096;
}

function isIdentifier(value: unknown): value is string {
  return typeof value === "string" && value.length > 0 && value.length <= 256;
}
