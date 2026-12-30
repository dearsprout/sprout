import { test } from "node:test";
import assert from "node:assert/strict";
import { assistantStatusLabel } from "../src/features/identity/assistant-status-label.ts";

const snap = (status, label, extra = {}) => ({ status, label, ...extra });
test("status line follows the server snapshot rather than local stream state", () => {
  assert.equal(assistantStatusLabel(snap("responding", "正在回复", { activityDescription: "核对资料" })), "正在回复");
  assert.equal(assistantStatusLabel(snap("working", "努力工作中", { activityDescription: "创建文件" })), "创建文件");
  assert.equal(assistantStatusLabel(snap("working", "努力工作中", { activityDescription: "  \n" })), "努力工作中");
  assert.equal(assistantStatusLabel(snap("working", "努力工作中", { activityDescription: "" })), "努力工作中");
  assert.equal(assistantStatusLabel(snap("awaiting_approval", "等待审批", { awaitingApprovalCount: 2 })), "等待审批 · 2 项");
  assert.equal(assistantStatusLabel(undefined), "状态未知");
});
