# 两日行程

单文件静态应用，入口为 [页面](index.html)。

## 适用场景

按天排列的出行计划、活动日程和对应预算表，内容在搭建时定格，无需跨次保存修改。

## 页面结构和风格

- **视觉风格**：`<body class="sp-tinted">` 设主色 `--seed: #37a6de`（海天蓝）和底色 `--paper: #e3b873`（沙滩暖底），`.sp-page.is-round` 圆体标题。
- **主视觉和布局**：首屏为海景渐变 `.sp-poster` 海报（含夕阳、三层海浪 SVG、帆船插图 `sprout-icon:sailboat` 和大标题），下沿压一张中缝打孔的双段车票卡片（上半程站次和 `sprout-icon:high_speed_train` 插图，下半票根 `.sp-stats` 显示耗时、住宿和预算）。中部通过 `.sp-segmented` 切换各天安排，每站以彩色圆角插图方框（`anchor`、`crab`、`bed`、`beach_with_umbrella`、`water_wave`、`dolphin` 等）和竖虚线串联成日程流；底部 `.sp-card` 内用 `.sp-segments` 分段条、`.sp-dot` 图例和 `.sp-table` 展示预算明细。

## 查询和动作

静态应用无服务端程序，不调用 `window.sproutApp`。页面通过经典内联 `<script>` 按 `data-day` 和 `data-panel` 切换日程面板，重新打开恢复默认选中第一天。

## 改造注意点

- 替换全部示例地名、车次、票价、营业时间和站点插图，并注明价格或班次的核对口径。
- 增减天数时同步增减 `data-day` 按钮和对应的 `data-panel` 区块。
- 预算表金额列使用 `.is-number` 右对齐，各项之和与顶部车票票根预算和 `.sp-segments` 份额保持一致。
