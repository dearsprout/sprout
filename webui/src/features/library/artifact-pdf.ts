import type { Artifact, ArtifactPDFCapability } from "@/client/api";

export function isPDFSource(artifact: Artifact) {
  return artifact.status === "ready" && (artifact.mediaType === "text/markdown" || artifact.mediaType === "text/plain")
    && Number.isSafeInteger(artifact.size) && artifact.size >= 0;
}

export function supportsPDF(artifact: Artifact, capability?: ArtifactPDFCapability, sourceBytes = artifact.size) {
  return isPDFSource(artifact) && capability?.available === true && Array.isArray(capability.mediaTypes)
    && capability.mediaTypes.includes(artifact.mediaType) && Number.isSafeInteger(capability.maxSourceBytes)
    && capability.maxSourceBytes > 0 && artifact.size <= capability.maxSourceBytes && sourceBytes <= capability.maxSourceBytes;
}

function filenameLeaf(value: string) {
  const leaf = value.split(/[\\/]/).at(-1)?.replace(/[\u0000-\u001f\u007f]/g, "").trim();
  return leaf && leaf !== "." && leaf !== ".." ? leaf : undefined;
}

export function pdfFilename(disposition: string | null, original: string) {
  let basic: string | undefined;
  let unicode: string | undefined;
  for (const part of disposition?.matchAll(/(?:^|;)\s*(filename\*?)\s*=\s*(?:"((?:\\.|[^"\\])*)"|([^;]*))/gi) ?? []) {
    const value = part[2] === undefined ? part[3].trim() : part[2].replace(/\\(.)/g, "$1");
    if (part[1].toLowerCase() === "filename*") {
      const encoded = /^utf-8'[^']*'(.*)$/i.exec(value);
      if (encoded) {
        try { unicode ??= filenameLeaf(decodeURIComponent(encoded[1])); }
        catch { /* Use the basic filename when the extended value is invalid. */ }
      }
    } else {
      basic ??= filenameLeaf(value);
    }
  }
  const name = filenameLeaf(original)?.replace(/\.(md|markdown|txt)$/i, "") || "sprout-file";
  return unicode ?? basic ?? `${name}.pdf`;
}

export function pdfRetryDelay(header?: string, now = Date.now()) {
  if (!header) return 0;
  const value = header.trim();
  const delay = /^\d+$/.test(value) ? Number(value) * 1000 : Date.parse(value) - now;
  return Number.isFinite(delay) ? Math.min(2_147_483_647, Math.max(0, delay)) : 0;
}
