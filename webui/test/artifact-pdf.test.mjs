import { test } from "node:test";
import assert from "node:assert/strict";
import { APIError, api } from "../src/client/api.ts";
import { pdfFilename, pdfRetryDelay, supportsPDF } from "../src/features/library/artifact-pdf.ts";

test("PDF export is limited to ready text artifacts and advertised byte limits", () => {
  const size = new TextEncoder().encode("中文").byteLength;
  const artifact = { id: "a", path: "note.md", name: "note.md", mediaType: "text/markdown", size, status: "ready" };
  const capability = { available: true, mediaTypes: ["text/markdown", "text/plain"], maxSourceBytes: size };
  assert.equal(supportsPDF(artifact, capability), true);
  assert.equal(supportsPDF({ ...artifact, mediaType: "text/plain" }, capability), true);
  assert.equal(supportsPDF(artifact), false);
  assert.equal(supportsPDF(artifact, { ...capability, available: false }), false);
  assert.equal(supportsPDF(artifact, { ...capability, mediaTypes: null }), false);
  assert.equal(supportsPDF(artifact, { ...capability, mediaTypes: ["text/plain"] }), false);
  assert.equal(supportsPDF({ ...artifact, status: "deleted" }, capability), false);
  assert.equal(supportsPDF({ ...artifact, mediaType: "image/png" }, capability), false);
  assert.equal(supportsPDF({ ...artifact, size: size + 1 }, capability), false);
  assert.equal(supportsPDF(artifact, capability, size + 1), false);
});

test("attachment filenames prefer UTF-8 and preserve quoted semicolons", () => {
  assert.equal(pdfFilename("attachment; filename=ascii.pdf; filename*=UTF-8'zh'%E4%B8%AD%E6%96%87.pdf", "other.md"), "中文.pdf");
  assert.equal(pdfFilename('attachment; filename="chapter; notes.pdf"', "other.md"), "chapter; notes.pdf");
  assert.equal(pdfFilename("attachment; filename*=UTF-8''%ZZ; filename=known.pdf", "other.md"), "known.pdf");
  assert.equal(pdfFilename("attachment; filename*=UTF-8''%2Ftmp%2Fleaf.pdf", "other.md"), "leaf.pdf");
  assert.equal(pdfFilename(null, "nested/中文.txt"), "中文.pdf");
});

test("the PDF request uses the artifact scope and keeps Retry-After", async () => {
  const originalFetch = globalThis.fetch;
  const controller = new AbortController();
  try {
    globalThis.fetch = async (url, options) => {
      assert.equal(url, "/api/v1/sessions/app%2Fname/artifacts/id%3Fname/pdf");
      assert.equal(options.signal, controller.signal);
      assert.equal(options.mode, "same-origin");
      return new Response("%PDF-1.4\n", { headers: { "Content-Type": "application/pdf", "Content-Disposition": "attachment; filename=keep.pdf" } });
    };
    const result = await api.artifactPDF("app/name", "id?name", controller.signal);
    assert.equal(await result.blob.text(), "%PDF-1.4\n");
    assert.equal(result.disposition, "attachment; filename=keep.pdf");
    globalThis.fetch = async () => new Response('{"error":"busy"}', { status: 503, headers: { "Retry-After": "3" } });
    await assert.rejects(api.artifactPDF("app/name", "id?name"), error => error instanceof APIError && error.status === 503 && error.retryAfter === "3");
    globalThis.fetch = async () => new Response("Not a PDF", { headers: { "Content-Type": "text/plain" } });
    await assert.rejects(api.artifactPDF("app/name", "id?name"), /有效的 PDF/);
    globalThis.fetch = async () => new Response(null, { status: 200, headers: { "Content-Type": "application/pdf" } });
    await assert.rejects(api.artifactPDF("app/name", "id?name"), /空的 PDF/);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("PDF retry accepts both delta seconds and HTTP date", () => {
  const now = Date.parse("Tue, 01 Dec 2026 01:02:03 GMT");
  assert.equal(pdfRetryDelay("3", now), 3000);
  assert.equal(pdfRetryDelay("Tue, 01 Dec 2026 01:02:04 GMT", now), 1000);
  assert.equal(pdfRetryDelay("Tue, 01 Dec 2026 01:01:00 GMT", now), 0);
  assert.equal(pdfRetryDelay("unavailable", now), 0);
});
