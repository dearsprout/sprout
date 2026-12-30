import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { createJiti } from "jiti";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";

const load = createJiti(import.meta.url, {
  alias: { "@": fileURLToPath(new URL("../src", import.meta.url)) },
  jsx: { runtime: "automatic" },
});
const { Timeline } = load("../src/features/activity/activity-list.tsx");
const { currentSteps, elapsedText, mergeActions } = load("../src/features/activity/activity-api.ts");

test("activity timeline keeps one flat section per executor across pages and updates", () => {
  const sections = ["主任务", "子任务 01 · 核对来源", "子任务 02 · 查看天气"].map((sectionTitle, sectionOrder) =>
    ({ sectionTitle, sectionOrder, sectionKey: String(sectionOrder) }));
  const step = (i, key, title) => ({ actionIndex: i, id: String(i), title, status: "success", sectionKey: String(key) });
  const actions = mergeActions([step(2, 1, "开始核对"), step(4, 2, "天气预报"), step(5, 1, "已结束"), step(6, 2, "过期")],
    [step(1, 0, "派出子任务：核对来源"), step(3, 1, "打开 example.com"), step(5, 1, "核对完成")], ["6"]);
  const html = renderToStaticMarkup(React.createElement(Timeline, { sections: sections.reverse(), steps: { actions } }));
  assert.deepEqual([...html.matchAll(/<h3[^>]*>(.*?)<\/h3>/g)].map((match) => match[1]), ["主任务", "子任务 01 · 核对来源", "子任务 02 · 查看天气"]);
  assert.equal(html.match(/border-t /g)?.length, 3); // Under the header and between the three sections.
  assert.doesNotMatch(html, /正在工作/);
  assert.doesNotMatch(html, /padding-inline-start|已结束|过期/);
  assert.match(html, /派出子任务：核对来源.*开始核对.*打开 example.com.*核对完成.*天气预报/);
});

test("a running activity ends in 正在工作 unless a step already shows it", () => {
  const sections = [{ sectionTitle: "主任务", sectionOrder: 0, sectionKey: "0" }];
  const step = (status) => ({ actionIndex: 1, id: "1", title: "读取文件", status, sectionKey: "0" });
  const render = (status, running) => renderToStaticMarkup(React.createElement(Timeline, { sections, steps: { actions: [step(status)] }, running }));
  assert.match(render("success", true), /读取文件.*正在工作/);
  assert.doesNotMatch(render("running", true), /正在工作/);
  assert.match(render("running", true), /aria-label="进行中"/);
  assert.doesNotMatch(render("success", false), /正在工作/);
});

test("each executor ends in its current step with the time it has taken", () => {
  const current = (kind, label, phase) => ({ kind, label, phase, startedAt: new Date(Date.now() - 200_500).toISOString() });
  const sections = [
    { sectionTitle: "主任务", sectionOrder: 0, sectionKey: "0", current: current("waiting_subtasks", "正在等待子任务") },
    { sectionTitle: "子任务 01 · 圣诞树", sectionOrder: 1, sectionKey: "1", current: current("thinking", "正在思考搭建方案", "规划") },
  ];
  const step = (status) => ({ actionIndex: 1, id: "1", title: "读取文件", status, sectionKey: "1" });
  const render = (actions, running = true) => renderToStaticMarkup(React.createElement(Timeline, { sections, steps: { actions }, running }));
  assert.match(render([step("success")]), /读取文件.*正在思考搭建方案.*规划 · 3 分 20 秒/);
  assert.match(render([]), /子任务 01 · 圣诞树.*正在思考搭建方案/); // Before the first step too.
  assert.doesNotMatch(render([]), /正在等待子任务|正在工作/);
  assert.doesNotMatch(render([step("success")], false), /正在思考/);
  // A running step already shows its tool; the parent's wait shows when nothing else does.
  const tool = [{ ...sections[1], current: current("tool", "正在读取文件") }];
  assert.equal(currentSteps(tool, [step("running")]).size, 0);
  assert.equal(currentSteps(tool, [step("success")]).size, 1);
  assert.deepEqual([...currentSteps(sections.slice(0, 1), []).keys()], ["0"]);
  assert.deepEqual([-5, 12_900, 200_000, 3_900_000].map(elapsedText), ["0 秒", "12 秒", "3 分 20 秒", "1 小时 5 分"]);
});
