在交互主聊需要就地查看、计算或操作一张卡片时使用 `widget.create`；需要长期反复使用的独立页面改用 `app.build`。

## 模板修订

新建前先用 `skill.open` 打开 `sprout-widget-design`，再用 `skill.read` 查 `references/catalog.json` 挑最接近的模板，保留 `sc-card` 类和结构并填入已核实的真实内容（涉及动画或三维另读 `references/interactive-canvas.md`），不留模板占位。已有卡片先用 `widget.read` 取源码，小修用 `widget.revise`，大改才重建。

## 片段约束

只传自足 HTML 根片段（最多 1 MiB），可内联 `style`、脚本和 SVG。图片限稳定公开无签名 HTTPS 链接或小型内嵌图标。不写整份 HTML 文档（禁 `doctype`、`html`、`head`、`body`、`base`、`meta`、`link`），禁表单、文件输入、嵌套文档、`object`、`embed`、音视频、远程代码或样式；禁止联网请求、页面跳转或自行访问存储。

## 主题布局

使用 `--sprout-widget-surface`、`--sprout-widget-surface-muted`、`--sprout-widget-text`、`--sprout-widget-muted`、`--sprout-widget-accent`、`--sprout-widget-on-accent` 适配明暗主题：`surface` 两个变量只作背景，上面的文字用 `text` 或 `muted`；用 `accent` 作底色时，文字用 `on-accent`。收缩列加 `min-width:0`，长串用 `overflow-wrap:anywhere`，SVG 带 `viewBox` 且宽 `100%`；内容高于 `4096` 时安排内部滚动。核对明暗主题、窄屏、遮挡、越界和倒置图形。

## 手势绘制状态

触控目标可见且至少 `44px`，避开长按。拖动用 Pointer Events、`setPointerCapture` 并处理 `pointercancel`；横拖保留 `touch-action:pan-y`，全向拖动区才用 `none`，留出页面滚动空间。重绘集中到一个 `canvas`，`devicePixelRatio` 上限 `2`，单 `requestAnimationFrame` 按时间差推进；离屏暂停、静止停绘，响应 `prefers-reduced-motion` 并保证静态可理解；普通过渡优先 `transform`、`opacity`。

用 `window.sproutWidget.getState(defaults)` 恢复状态，拖动过程只重绘、不每帧写入，仅在结束手势等稳定时机用 `window.sproutWidget.setState(next)` 提交完整精简 JSON 对象（最多 64 KiB）。监听 `window` 的 `sprout-widget-state` 按 `event.detail.state` 重绘，绝不回写造成循环。

## 回执展示

`display_text`、`fallback_text` 限单行短文（最多 120 字，禁控制字符），后者缺省沿用前者。写出 HTML 不等于已展示：`present_now` 为 `true` 且回执 `presented` 为 `true` 时，省去嵌入也不要再调 `widget.present`；否则需文中展示时把 `embed_token` 原样单独一行放一次（不拆分、不进代码围栏，单条回复最多四张，超出走降级），或改用 `widget.present`。
