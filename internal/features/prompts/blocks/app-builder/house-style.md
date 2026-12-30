# Sprout 样式系统

## 注入和整页风格

- 宿主自动注入 `sprout-app.css`，提供基础重置、整页配色推导、字号阶梯和标准组件。页面不重复声明已定义变量、基础重置或组件类，内联 `<style>` 只写本应用布局、材质底面和主题形状。
- 新应用默认 `<body class="sp-tinted">`，在 `<style>` 设 `--seed`（按需加 `--paper`），公共样式会明显体现到纸底、卡片和深色版，详见色彩规范。
- 明暗主题跟随宿主设置在根节点的 `html[data-theme="light"]` 或 `html[data-theme="dark"]`。

## 字体和字号

- 给 `.sp-page` 加字体类切换标题（`.sp-title-1` 至 `.sp-title-3`）和大数字（`.sp-figure`）字族；正文、表单和长列表保持默认无衬线以保证易读：
  - `is-round`：圆体（日常、打卡、生活、计划）。
  - `is-serif`：衬线（阅读、报纸、收藏书架、长报告）。
  - `is-mono`：等宽（仪表盘、趋势、档案、流程手册）。
  - 不加类时使用默认无衬线。
- 字号和排版类：标题 `.sp-title-1`、`.sp-title-2`、`.sp-title-3`、`.sp-headline`；正文 `.sp-body`、`.sp-callout`、`.sp-footnote`、`.sp-caption`；字重 `.sp-medium`、`.sp-semibold`；`.sp-quiet`（弱化文字）、`.sp-prose`（长文行高段距）、`.sp-number`（等宽数字）、`.sp-figure` 和 `.sp-unit`（大数字及缩小单位，`.is-small` 为次级尺寸）。

## 标准组件类

进度和图表类统一用 `--value` 传 0 到 1 比例（`.sp-segments` 子项传份额），用 `--c` 指定颜色（缺省 `--mark`）。

### 布局容器

- `.sp-page`：主容器，含宽度上限和安全区内边距。
- `.sp-poster`：首屏大色块，向上延伸到顶栏下方，内部文字、按钮、分段和进度自动切换为可读配色。按主题决定是否使用，不必每页都放（借书卡、报纸、书架、咖啡壶、牌桌模板就没用）。
- `.sp-stack`、`.sp-cluster`：纵栈和横组（`--gap`）；`.sp-grid`：自适应网格（`--min`、`--gap`）；`.sp-head`：两端对齐标题行；`.sp-card`：独立分组卡片（不把整页内容都放进白卡片）；`.sp-list`、`.sp-row`：分隔列表和行项（主列 `.is-main`）。

### 数据展示

- `.sp-badge`：徽标（`.is-accent`、`.is-success`、`.is-warning`、`.is-danger`）；`.sp-stats`：横向等分 `<dl>` 指标栏；`.sp-meter`：横进度条；`.sp-ring`：环形进度（`--size`、`--thick`）；`.sp-segments` 和 `.sp-dot`：比例条和图例色块；`.sp-columns`：柱形图（重点柱 `.is-key`）；`.sp-chart`：SVG 折线图（`.grid`、`.goal`、`.line`、`.area`、`.point`）；`.sp-table`：表格（数值列 `.is-number`）；`.sp-timeline`：时间轴（次要节点 `.is-minor`）；`.sp-disclosure`：原生 `<details>` 折叠块。

### 交互和反馈

- `.sp-button`（`.is-primary`、`.is-secondary`、`.is-ghost`、`.is-danger`、`.is-icon`、`.is-wide`）、`.sp-input`（`.is-figure` 大号数值）、`.sp-select`、`.sp-textarea`、`.sp-field`、`.sp-check`（`aria-pressed`）、`.sp-segmented`、`.sp-tabs`、`.sp-chips`（`aria-pressed`）、`.sp-range`（`--value`）。
- `.sp-empty`（列表或筛选无结果时的局部空态，不拿来顶替无数据首屏）、`.sp-slot`（虚线空位，用 `--c` 指定颜色，无数据时用来画出主题结构；能点按触发操作的用 `<button class="sp-slot">`，纯装饰空位加 `aria-hidden="true"`）、`.sp-ruled`（横格纸底，用 `--line` 指定行高，默认 `34px`）、`.sp-notice`（状态或错误重试条，`.is-danger`）、`.sp-toast`（底部轻提示）、`dialog.sp-sheet`（原生 `<dialog>` 弹层，替代浏览器原生弹窗，已处理安全区）。

## 插图和界面图标

- **主题插图**：写 `<img class="sp-art" alt="" src="sprout-icon:图标名">`，尺寸用 `--size`（默认 56px）；JS 里写完整引号字符串 `"sprout-icon:图标名"`。名称从 `extensions/skills/sprout-app-building/references/app-icons.tsv` 选，不编造、不加路径或后缀。单页一般不超过 10 种，用于首屏、分类和空状态。宿主在审计和发布时自动展开，禁止读取或粘贴 base64。
- **界面操作图标**：用 `<span class="sp-icon" data-icon="名称"></span>`（继承 `currentColor`），名称核对 `extensions/skills/sprout-app-building/references/icons.md`。独立图标按钮加中文 `aria-label`，纯装饰加 `aria-hidden="true"`，不用表情符号替代。
