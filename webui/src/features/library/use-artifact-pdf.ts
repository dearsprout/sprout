import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { APIError, api } from "@/client/api";
import type { Artifact, ArtifactPDFCapability } from "@/client/api";
import { isPDFSource, pdfFilename, pdfRetryDelay, supportsPDF } from "./artifact-pdf";
import { deliverFile, ShareFailure } from "@/lib/download-file";

type DownloadState = { scope: string } & (
  { kind: "pending" } | { kind: "failed"; message: string; retryUntil?: number }
);

function failedMessage(failure: unknown) {
  if (failure instanceof ShareFailure) return failure.message;
  if (!(failure instanceof APIError)) return "无法下载 PDF，请重试。";
  switch (failure.status) {
    case 404: return "当前无法找到文件的 PDF 导出入口。";
    case 413: return "文件超过 PDF 导出的大小限制。";
    case 415: return "当前文件格式不适合导出 PDF。";
    case 422: return "服务无法将这份文件转换为 PDF。";
    case 503: return "PDF 服务暂时不可用。";
    case 504: return "生成 PDF 超时，请重试。";
    default: return "无法下载 PDF，请重试。";
  }
}

export function useArtifactPDF(sessionID: string | undefined, artifact: Artifact | undefined,
  sourceBytes: number | undefined, onDeleted: () => void) {
  const scope = sessionID && artifact && sourceBytes !== undefined && isPDFSource(artifact)
    ? `${sessionID}\0${artifact.id}` : undefined;
  const [capability, setCapability] = useState<{ scope: string; pdf: ArtifactPDFCapability }>();
  const [download, setDownload] = useState<DownloadState>();
  const request = useRef<AbortController>(undefined);
  const status = download?.scope === scope ? download : undefined;
  const offered = Boolean(scope && artifact && capability?.scope === scope && supportsPDF(artifact, capability.pdf, sourceBytes));
  const retryUntil = status?.kind === "failed" ? status.retryUntil : undefined;
  const allowed = offered && status?.kind !== "pending" && retryUntil === undefined;

  useEffect(() => {
    if (!scope) return;
    const controller = new AbortController();
    void api.artifactCapabilities(controller.signal).then(({ pdf }) => {
      if (!controller.signal.aborted) setCapability(pdf ? { scope, pdf } : undefined);
    }).catch(() => {
      if (!controller.signal.aborted) setCapability(undefined);
    });
    return () => controller.abort();
  }, [scope]);

  const abort = useCallback(() => {
    request.current?.abort();
    request.current = undefined;
  }, []);

  useLayoutEffect(() => abort, [scope, abort]);

  useEffect(() => {
    if (retryUntil === undefined) return;
    const timer = window.setTimeout(() => {
      setDownload(current => current && current.scope === scope && current.kind === "failed" && current.retryUntil === retryUntil
        ? { ...current, retryUntil: undefined } : current);
    }, Math.max(0, retryUntil - Date.now()));
    return () => window.clearTimeout(timer);
  }, [retryUntil, scope]);

  const cancel = useCallback(() => {
    abort();
    setDownload(undefined);
  }, [abort]);

  async function start() {
    if (!allowed || !scope || !sessionID || !artifact || request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setDownload({ scope, kind: "pending" });
    try {
      const { blob, disposition } = await api.artifactPDF(sessionID, artifact.id, controller.signal);
      if (controller.signal.aborted || request.current !== controller) return;
      await deliverFile(blob, pdfFilename(disposition, artifact.name));
      setDownload(undefined);
    } catch (failure) {
      if (controller.signal.aborted || request.current !== controller) return;
      if (failure instanceof APIError && failure.status === 410) {
        setDownload(undefined);
        onDeleted();
        return;
      }
      const delay = failure instanceof APIError && failure.status === 503 ? pdfRetryDelay(failure.retryAfter) : 0;
      setDownload({ scope, kind: "failed", message: failedMessage(failure), retryUntil: delay > 0 ? Date.now() + delay : undefined });
    } finally {
      if (request.current === controller) request.current = undefined;
    }
  }

  return { offered, allowed, status, cancel, start };
}
