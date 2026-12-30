# 静态应用基础脚手架

本目录是新建静态应用（`kind: "static"`）的默认起点，仅包含单文件 [页面](index.html)。

## 适用场景

- 固定内容展示、专题整理、资料手册、参考卡片集或单次浏览内的本地筛选和计算。
- 不需要跨次打开保存用户录入，也不需要模型推理、联网检索、生图、定时刷新或后台任务。涉及上述需求时改用 `dynamic-base`。

## 页面结构和风格

- **示例风格**：`<body class="sp-tinted">` 设主色 `--seed: #ffcc33`（行李牌亮黄），`.sp-page.is-round` 圆体标题。新建应用以此脚手架起步时，须按本应用主题换掉黄色行李牌风格、主色、插图和首屏。
- **主视觉和布局**：首屏为亮黄 `.sp-poster` 海报，配大标题、简介和右下角行李箱插图（`sprout-icon:luggage`）；中部用 `.sp-segmented` 按 `data-filter` 筛选范围；下方是左侧带圆孔的彩色行李牌卡片网格，每张牌按 `--series-*` 混底并配主题插图（`ticket`、`round_pushpin`、`alarm_clock`、`key`）。
- **样式和脚本边界**：自动接入宿主注入的 `sprout-app.css`，由 `--seed` 推导明暗两套语义变量，主题跟随 `html[data-theme="light|dark"]`；不使用 `prefers-color-scheme` 或主题开关。界面图标用 `.sp-icon`（核对 `references/icons.md`），主题插图用 `.sp-art`（`sprout-icon:图标名`，核对 `references/app-icons.tsv`）。只写内联经典 `<script>`，不用 `type="module"`、`eval()`、`new Function(...)` 或本地持久化存储；展示快照数据时标明采集时刻和来源。
