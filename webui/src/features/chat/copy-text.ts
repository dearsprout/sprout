/**
 * Copies plain text to the system clipboard. The async Clipboard API only exists in secure contexts, so Sprout
 * opened over plain HTTP on the local network falls back to a selected, off-screen textarea and `copy`, which
 * browsers still allow inside a user gesture. Resolves to whether the text reached the clipboard.
 */
export async function copyPlainText(
  text: string,
  env: { clipboard?: Pick<Clipboard, "writeText">; document?: Document } = {
    clipboard: typeof navigator === "undefined" ? undefined : navigator.clipboard,
    document: typeof document === "undefined" ? undefined : document,
  },
): Promise<boolean> {
  if (env.clipboard) {
    try {
      await env.clipboard.writeText(text);
      return true;
    } catch {
      // Permission denied or document not focused; fall back to execCommand below.
    }
  }
  const doc = env.document;
  if (!doc?.body) return false;
  const area = doc.createElement("textarea");
  area.value = text;
  area.setAttribute("readonly", "");
  area.setAttribute("aria-hidden", "true");
  area.style.position = "fixed";
  area.style.top = "0";
  area.style.left = "-9999px";
  area.style.opacity = "0";
  const active = doc.activeElement as HTMLElement | null;
  const selection = doc.getSelection();
  const ranges = selection ? Array.from({ length: selection.rangeCount }, (_, index) => selection.getRangeAt(index)) : [];
  doc.body.appendChild(area);
  try {
    area.select();
    area.setSelectionRange(0, text.length);
    return doc.execCommand("copy");
  } catch {
    return false;
  } finally {
    area.remove();
    if (selection) {
      selection.removeAllRanges();
      for (const range of ranges) selection.addRange(range);
    }
    active?.focus?.({ preventScroll: true });
  }
}
