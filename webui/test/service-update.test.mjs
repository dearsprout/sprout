import assert from "node:assert/strict";
import test from "node:test";
import { updateNotice, updateText } from "../src/features/settings/update-text.ts";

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
