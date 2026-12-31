import assert from "node:assert/strict";
import test from "node:test";
import { availableUpdates, updateNotice, updateText } from "../src/features/settings/update-text.ts";

const status = { currentVersion: "0.1.0", mode: "notify", state: "idle", progress: 0, managed: true };

test("a restart during the update is not reported as a failure", () => {
  assert.equal(updateText({ ...status, state: "installing", progress: 80 }, true), "正在重新启动");
  assert.equal(updateNotice({ ...status, state: "installing", lastResult: { success: false, error: { error: "旧错误" } } }), undefined);
});

test("only the update started here is announced as finished", () => {
  const lastResult = { id: "a", toVersion: "0.2.0", success: true };
  assert.deepEqual(updateNotice({ ...status, lastResult }, "a"), { ok: true, text: "已更新到 0.2.0。" });
  assert.equal(updateNotice({ ...status, lastResult }, "b"), undefined);
});

test("a failed update keeps its reason after reconnecting", () => {
  const lastResult = { id: "a", toVersion: "0.2.0", success: false, error: { error: "新版本未通过启动检查。", code: "update_start_failed" } };
  assert.deepEqual(updateNotice({ ...status, lastResult }, "a"), { ok: false, text: "新版本未通过启动检查。" });
});

test("Mac availability is independent of service connectivity, mode and version", () => {
  const release = { ...status, state: "available", latestVersion: "1.2.0" };
  assert.deepEqual(availableUpdates(release), { server: "1.2.0", mac: undefined });
  assert.deepEqual(availableUpdates(release, "1.0.0"), { server: "1.2.0", mac: "1.0.0" });
  for (const data of [undefined, status, { ...release, mode: "off" }, { ...release, state: "checking" }]) {
    assert.deepEqual(availableUpdates(data, "1.3.0"), { server: undefined, mac: "1.3.0" });
  }
  assert.deepEqual(availableUpdates(status, ""), { server: undefined, mac: undefined });
  assert.equal(availableUpdates({ ...release, mode: "off" }, undefined, true).server, "1.2.0");
  assert.equal(updateText({ ...release, state: "failed" }), "更新失败");
  assert.equal(updateText({ ...status, state: "failed" }), "检查失败");
});

test("download progress is overall progress, with verification before installation", () => {
  const download = { ...status, state: "downloading", progress: 36 };
  assert.equal(updateText(download), "正在下载 · 总进度 36%");
  assert.equal(updateText({ ...download, progress: 80 }), "正在校验升级文件");
  assert.equal(availableUpdates({ ...download, latestVersion: "2.0.0" }).server, undefined);
});

test("a newer check failure takes precedence over an earlier installation receipt", () => {
  const lastResult = { id: "a", toVersion: "1.2.0", success: true };
  const error = { code: "update_fetch_failed", error: "未能检查更新" };
  assert.deepEqual(updateNotice({ ...status, state: "failed", lastResult, error }, "a"), { ok: false, text: error.error });
});

test("old failures and older public builds do not produce a default warning", () => {
  const lastResult = { id: "old", success: false, error: { code: "update_start_failed", error: "旧错误" } };
  assert.equal(updateNotice({ ...status, lastResult }), undefined);
  const previous = { ...status, state: "failed", error: { code: "update_downgrade", error: "不能降级" } };
  assert.equal(updateNotice(previous), undefined);
  assert.equal(updateText(previous), "暂无可用更新");
});
