# 色彩规范

## 主题跟随

- 页面明暗主题由宿主通过 `html[data-theme="light"]` 和 `html[data-theme="dark"]` 控制。
- 禁止使用 `@media (prefers-color-scheme: ...)`，禁止在页面内添加主题切换按钮或持久化主题偏好的逻辑。

## 新建应用配色

- 新应用默认 `<body class="sp-tinted">`，在 `<style>` 写 `body { --seed: 颜色; }`，需要独立纸底或氛围底时加 `--paper: 颜色;`。公共样式会把 `--seed` 和 `--paper` 明显体现到纸底、卡片、边框、按钮、标记和深色版，不再手写基础表面和文字色值。
- 用户指定颜色时以用户为准；未指定颜色但 `style_preferences` 有适用的视觉偏好时，配色贴合偏好；仅当用户要求跟随 Sprout 主题色时，不加 `sp-tinted`，也不设 `--seed`、`--paper`。
- 色彩分配：
  - **大面积底色**：整页铺在 `--background`（带 `--paper` 底色），正文用 `--foreground`，次级区用 `--muted`、`--muted-foreground`、`--tint`、`--border`、`--hairline`、`--track` 区分；不要把所有内容都放在白卡片上，`.sp-card`（`--card` / `--card-foreground`）只包需要分组的模块。
  - **主色块**：整页保留一处视觉重心，用 `.sp-poster`（`--poster` / `--poster-ink`）或用 `color-mix` 基于语义变量合成主题实物底面。
  - **点缀色**：`--primary` / `--primary-foreground` 用于主按钮和选中态，`--mark` 用于数据线和刻度；状态色用 `--danger`、`--success`、`--warning`；分类色 `--series-1` 到 `--series-5` 随分类固定、不随排名变，超五类归入「其他」用 `--muted-foreground`，颜色旁必须有文字标签。
- 确需自定义深色修正（如 `:root[data-theme="dark"] body { --seed: ... }`）时，必须在明暗两套主题下核对对比度。

## 编辑应用配色

- 编辑已有应用默认保持原有风格和配色（`sp-tinted`、`--seed`、`--paper` 及明暗映射），仅在用户明确要求换风格或改色时调整；用户要求跟随 Sprout 主题色时移除 `sp-tinted` 及 `--seed`、`--paper`。
- 编辑新增的元素沿用当前语义变量，在浅色和深色模式下保持可读。
