import { test } from "node:test";
import assert from "node:assert/strict";
import { attentionLabel, reviewTime, goalDetailText, goalEntryText, goalHeading, goalListPreview, goalRowSubtitle, goalStatusPresentation, goalCompletionAction } from "../src/features/goals/goal-text.ts";

test("a missing title falls back to the body's first line and the detail drops that line", () => {
  const goal = { body: "每周跑步三次\n先从 3 公里开始\n周末加长" };
  assert.equal(goalHeading(goal), "每周跑步三次");
  assert.equal(goalDetailText(goal), "先从 3 公里开始\n周末加长");
  assert.equal(goalListPreview(goal), "先从 3 公里开始\n周末加长");
});

test("a body equal to its title has no detail; a summary wins over the body", () => {
  assert.equal(goalDetailText({ title: "读完一本书", body: "读完一本书" }), undefined);
  assert.equal(goalListPreview({ title: "读完一本书", body: "读完一本书", summary: "本月" }), "本月");
  assert.equal(goalListPreview({ title: "读完一本书", body: "读完一本书", summary: "" }), undefined);
  assert.equal(goalDetailText({ title: "标题", body: "另一段正文" }), "另一段正文");
});

test("row subtitles follow the subtitle option, then show non-active status except for finished goals", () => {
  const paused = { title: "存钱", body: "存钱", status: "paused" };
  assert.equal(goalRowSubtitle(paused, true), "已暂停");
  assert.equal(goalRowSubtitle({ ...paused, summary: "每月 500" }, false), "已暂停");
  assert.equal(goalRowSubtitle({ ...paused, summary: "每月 500" }, true), "每月 500");
  assert.equal(goalRowSubtitle({ ...paused, status: "completed" }, false), undefined);
  assert.equal(goalRowSubtitle({ ...paused, status: "active" }, false), undefined);
  assert.equal(goalStatusPresentation("archived"), "已归档");
  assert.equal(goalCompletionAction("completed"), "重新打开目标");
  assert.equal(goalCompletionAction("paused"), "标记为完成");
});

test("timeline entries take their title from the entry, the first line, or the progress label", () => {
  assert.deepEqual(goalEntryText({ kind: "created", body: "开始" }, true), { title: "新增事项", detail: "开始" });
  assert.deepEqual(goalEntryText({ kind: "created", title: "跑步", body: "开始" }, false), { title: "设定目标", detail: "开始" });
  assert.deepEqual(goalEntryText({ kind: "progress", title: "第一周", body: "跑了 3 次" }, false), { title: "第一周", detail: "跑了 3 次" });
  assert.deepEqual(goalEntryText({ body: "周报\n完成 80%" }, false), { title: "周报", detail: "完成 80%" });
  assert.deepEqual(goalEntryText({ body: "只有一行" }, false), { title: "记录进展", detail: "只有一行" });
});

test("tracking attention and review times are distinct from the subtitle", () => {
  assert.equal(attentionLabel("new_information"), "有新进展");
  assert.equal(attentionLabel("user_action_required"), "待你处理");
  assert.equal(attentionLabel("does_not_need_attention"), "暂无需处理");
  assert.equal(reviewTime(null), undefined);
  assert.equal(reviewTime("bad"), undefined);
  assert.equal(reviewTime("2031-06-01T08:00:00+08:00"), reviewTime("2031-06-01T00:00:00Z"));
  assert.match(reviewTime("2031-06-01T00:00:00Z"), /2031/);
});
