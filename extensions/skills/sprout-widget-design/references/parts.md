# Sprout 卡片部件速查

共享外壳自动注入 `<style id="sprout-cards">`。以下类名和 CSS 变量与 `widget_shell.html` 一致，适用于模板组合或局部调整。

## 根容器

使用 `<article class="sc-card" data-category="...">` 包住整张卡片，保留内容内边距。普通片段的 `#root` 和 `.sc-card` 均透明，底色和圆角由聊天宿主统一绘制。不要给根容器添加背景、描边、圆角、阴影或外边距。

| `data-category` | 适用主题 |
| --- | --- |
| `data` | 统计、存储、排行、趋势、指标对比（默认强调色） |
| `plan` | 里程碑、日程、清单、会议、倒计时 |
| `money` | 账单、预算、分账、支出构成、价格追踪、行情、商品、订阅 |
| `travel` | 航班、火车、住宿、行程、地点、通勤、出游路线 |
| `life` | 预约、演出票、电影场次、联系人、包裹、车辆、日常事务 |
| `health` | 运动记录、步数、健康目标、体育比赛 |
| `nature` | 用电、能耗、环境数据、食谱、习惯打卡 |
| `reading` | 阅读进度、学习章节、资讯摘要、书影音推荐 |
| `weather` | 天气预报、降水提醒 |

## 颜色变量

卡片内优先用 `--sc-*` 变量，自定义交互控件可配合 `--sprout-widget-*` 变量：

- 类别与语义：`--sc-accent`（类别强调色，用于文字）、`--sc-fill`（同色系的明亮版，只用于图标底和图表，不作文字色）、`--sc-up`（上升/正向）、`--sc-down`（下降/负向）、`--sc-warn`（警示）；对应文字色类 `.sc-up`、`.sc-down`、`.sc-warn`。行情和价格涨跌用 `.sc-rise`（红）、`.sc-fall`（绿）。
- 多系列图表：`--sc-1` 至 `--sc-6`。
- 卡片排版使用 `--sc-ink`（主文字）、`--sc-muted`（弱化文字）、`--sc-rule`（细分隔线）、`--sc-tint`（淡底高亮）、`--sc-inset`（明细底板）、`--sc-pad`（内边距）。
- `--sprout-widget-bubble` 与助理气泡同色，仅用于环形图镂空、堆叠条分隔、时间线圆点外圈和局部浅底的混色基准。类别强调色用于文字、图表和局部高亮。
- 宿主通用变量包括 `--sprout-widget-surface`、`--sprout-widget-surface-muted`、`--sprout-widget-text`、`--sprout-widget-muted`、`--sprout-widget-border`、`--sprout-widget-accent`、`--sprout-widget-on-accent`、`--sprout-widget-focus`、`--sprout-widget-font-size`。

## 顶栏标题

- `.sc-top`：顶栏弹性容器，两端对齐。
  - `.sc-kind`：左侧类别或归属，可带 `viewBox="0 0 24 24" aria-hidden="true"` 的内联线性图标（外壳自动加类别色圆角底，描边为白色）。
  - `.sc-status`：右侧胶囊状态，可叠加 `.sc-up`、`.sc-down`、`.sc-warn`。
- `.sc-title`：主标题（写对象本身）。
- `.sc-sub`：次要说明或弱化文字。将 `.sc-title` 与 `.sc-sub` 或 `.sc-value` 放在同一 `<div>` 内可获得紧凑间距。

```html
<header class="sc-top">
  <span class="sc-kind">本月预算</span>
  <span class="sc-status sc-warn">已用 90%</span>
</header>
<div>
  <h2 class="sc-title">外出就餐还剩</h2>
  <p class="sc-sub">按剩余天数平摊</p>
</div>
```

## 数值明细

- `.sc-value`：主数值行，内含 `.sc-number`（大号等宽数字）、`.sc-unit`（单位）、`.sc-delta`（涨跌幅度，配合 `.sc-up` / `.sc-down` / `.sc-warn`）。
- `.sc-panel`：自适应多列标签值网格（`<dl class="sc-panel"><div><dt>...</dt><dd>...</dd></div></dl>`），自带浅色底板，放两到三项短明细。
- `.sc-row`：两端对齐弹性行，用于补充行或图例条目。

## 图表部件

- **堆叠占比条（`.sc-stack`）**：子项用 `--pct` 设百分比、`--series` 设颜色，配合 `.sc-legend` 展示图例。
  ```html
  <div class="sc-stack" aria-hidden="true">
    <i style="--pct:36%;--series:var(--sc-1)"></i>
    <i style="--pct:19%;--series:var(--sc-2)"></i>
  </div>
  <ul class="sc-legend">
    <li class="sc-row" style="--series:var(--sc-1)">视频素材<strong>180 GB</strong></li>
    <li class="sc-row" style="--series:var(--sc-2)">应用程序<strong>95 GB</strong></li>
  </ul>
  ```
- **单条进度（`.sc-track`）**：可加 `role="progressbar" aria-label="..." aria-valuenow="90"`，子项 `<i style="--pct:90%;--series:var(--sc-3)"></i>`。
- **分项对比条（`.sc-bars`）**：每项 `<li>` 内依次放 `.sc-row`（名称与数值）和 `.sc-track`（按最大值归一的 `--pct`）。
- **环形图（`.sc-distribution` + `.sc-ring`）**：`.sc-ring` 通过 `--slices` 传入 `conic-gradient` 扇区起止比例，内部用 `.sc-center` 展示居中汇总；旁边放 `.sc-legend` 或 `.sc-total`。
  ```html
  <div class="sc-distribution">
    <div class="sc-ring" style="--slices:var(--sc-1) 0 45%,var(--sc-2) 45% 70%,var(--sc-rule) 70% 100%">
      <div class="sc-center"><span class="sc-sub">共计</span><strong>¥3,600</strong></div>
    </div>
    <ul class="sc-legend">...</ul>
  </div>
  ```
- **柱状图（`.sc-columns`）**：`<ol class="sc-columns" aria-label="...">`，每项 `<li>` 用 `--value`（0 到 1 的相对高度）和可选 `--series`，内放 `<strong>数值</strong><span>标签</span>`。
- **趋势折线（`.sc-trend`）**：`<figure>` 内放 `<svg class="sc-trend" viewBox="0 0 300 80" preserveAspectRatio="none" role="img" aria-label="完整数据点">`，`<polyline>` 画折线，可选 `<polygon>` 画淡底面积；底部用 `<figcaption class="sc-axis">` 排首尾刻度。
- **行内走势（`.sc-spark`）**：放在 `.sc-list` 的名称和 `.sc-end` 之间，`<svg class="sc-spark sc-rise" viewBox="0 0 80 30" preserveAspectRatio="none" role="img" aria-label="走势说明"><polyline points="..."/></svg>`。
- **区间条（`.sc-range`）**：多日气温用，每个 `<li>` 依次放日期、天气、最低温、`.sc-track`、最高温。`<i>` 的 `--start` 和 `--pct` 是起点和跨度，按全部日期的最低与最高值归一。
- **一周打卡（`.sc-week`）**：`<ol class="sc-week">` 放七个 `<li aria-label="周一已完成">一</li>`，完成项加 `class="sc-hit"`，当天加 `aria-current="date"`。

## 流程条目

- **阶段进度（`.sc-stages`）**：`<ol class="sc-stages">`，已完成项加 `class="sc-done"`，当前阶段加 `aria-current="step"`。
- **清单列表（`.sc-list`）**：`<ul class="sc-list">`，勾选符号用 `.sc-check`（带 `aria-label="已完成"` 或 `"未完成"`），已完成文字加 `.sc-done`。
- **时间轴（`.sc-timeline`）**：`<ol class="sc-timeline"><li><time>13:30</time><div><strong>事项</strong><p class="sc-sub">地点</p></div></li></ol>`。
- **起止路线（`.sc-route`）**：三列布局，首尾为 `<div><strong>时刻</strong>地点<p class="sc-sub">附注</p></div>`，中间为 `<span>耗时</span>`。时刻有变动时，在新时刻前放 `<s class="sc-was" aria-label="原定 10:00">10:00</s>`。
- **中转停留（`.sc-gap`）**：`<p class="sc-gap">成都停留 2 时 45 分</p>`，放在两段 `.sc-route` 之间，两侧自带细线。
- **行尾数值（`.sc-end`）**：放在 `.sc-list` 的 `<li>` 末尾，右对齐显示价格、距离或余票，可带一行 `.sc-sub`。
- **并排对比表（`.sc-matrix`）**：`<table class="sc-matrix">`，表头放商品图 `.sc-thumb` 和名称，首列用 `<th scope="row">` 写规格名（也可用于比赛分节得分），每行较优的一项用 `<strong>`。最多三件商品、五行规格。
- **比分（`.sc-score`）**：依次放主队 `<div>`、`<strong aria-label="98 比 91">98 : 91</strong>`、客队 `<div>`，主客场写在 `.sc-sub`。

## 图像页脚

- **通栏封面（`.sc-cover`）**：必须作为 `.sc-card` 的首个子元素，自动贴边并按 3:1 裁切，支持 `<img>` 或 `<svg>`。
- **侧边方图（`.sc-side` + `.sc-thumb`）**：`.sc-side` 内放方形 `.sc-thumb`（`<img>` 或 `<svg>`）及右侧标题说明。书影封面加 `.sc-poster` 改为 3:4 竖版。
- **行动要点（`.sc-action`）**：淡底提示条，只放一条期限、注意事项或待办，没有就省略。
- **来源页脚（`.sc-source`）**：`<footer class="sc-source"><span>数据来源</span><span>核对时间</span></footer>`。
