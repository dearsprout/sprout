# 底片归档指南

单文件静态应用，入口为 [页面](index.html)。

## 适用场景

整理操作手册、资料清单或分步指南。

## 页面结构和风格

- **视觉风格**：`<body class="sp-tinted">` 设主色 `--seed: #e2502f`（胶片橙红）和纸底 `--paper: #c9a27e`（暖灰纸），`.sp-page.is-mono` 等宽标题和序号，不使用 `.sp-poster`。
- **主视觉和布局**：顶部为标题和 `.sp-prose` 导语；主视觉是一条深底带上下齿孔的横向三格胶片条（配 `label`、`film_frames`、`framed_picture` 插图），点击任意一格即可展开并定位到对应步骤。主体为带等宽序号的虚线分隔 `<details class="sp-disclosure">` 折叠步骤（含微倾浅黄贴纸样式的命名示例）和「展开全部 / 收起全部」按钮；底部是淡底收尾提醒卡片（配 `sprout-icon:magnifying_glass_tilted_left` 插图）。
- **交互和脚本**：原生折叠保留键盘操作，经典内联脚本只更新当前页面状态，重新打开恢复初始折叠态。
