import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";

// R5-UI-02: the resource library offers no upload or import. This is a source-level guard (not a UI test):
// the library must not mount the image/video importers, while chat attachments keep both.
const read = (path) => readFile(new URL(`../src/${path}`, import.meta.url), "utf8");

test("the resource library mounts no image or video importer", async () => {
  const resources = await read("features/library/resources.tsx");
  assert.doesNotMatch(resources, /image-import|video-import|ImageImport|VideoImportControl|useVideoCapability|indexedDB/);
  // 系统文件 is the instance file root (sprout.fs.v1, docs/tech/api/filesystem.md), with its own upload; the
  // resource library itself still imports nothing.
  assert.match(resources, /openSystemFiles\(\)/, "系统文件 opens the instance file browser");
});

test("chat attachments keep the image and video importers", async () => {
  const desktop = await read("app/app.tsx");
  assert.match(desktop, /<ImageImport [^>]*attachToChat/);
  assert.match(desktop, /<ChatVideoImport /);
  // On phones chosen media waits in the composer and goes out with the message.
  const chat = await read("features/chat/chat.tsx");
  assert.match(chat, /<AddPanel /);
  assert.match(await read("features/chat/composer.tsx"), /<ComposerAttachmentTray /);
});
