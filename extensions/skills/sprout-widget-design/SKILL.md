---
name: sprout-widget-design
metadata:
  title: 卡片设计
description: 使用 Sprout 卡片库制作或修改聊天内联卡片与小型交互控件时查阅，包含模板挑选、内容规则、样式约束、动画画布、手势操作和状态接口。
---

# 卡片设计

聊天小部件直接嵌在对话消息中，适合呈现结构清晰的紧凑结果或小型交互控件。Web 和 iOS 共享外壳内置的 `<style id="sprout-cards">` 样式，无需引用外部 CSS 或复制样式表。

参考文件：
- 模板目录：`skill.read({"id":"sprout-widget-design","path":"references/catalog.json"})`
- 部件速查：`skill.read({"id":"sprout-widget-design","path":"references/parts.md"})`
- 动画和立体画布：`skill.read({"id":"sprout-widget-design","path":"references/interactive-canvas.md"})`

## 适用场景

与会话呈现路由保持一致：
- **用卡片**：需要在聊天里看图表、数值对比、进度、行程、地点、车票、航班、酒店、商品、账单、天气、预约、联系人、影讯、比分、行情、打卡或轻量试算时，调用 `widget.create`（文件版用 `widget.create_from_file`）。
- **用文字**：少数几个数字、简短清单或一两句话能说清楚的答复直接走文字；复核确认无变动时不再另发卡片。
- **用快捷回复**：需要用户从几个选项里选一句时，用 `chat.create_options`。
- **用应用**：需要长期保留、反复打开、定时更新或多页面的文档、面板、应用，交给 `app.build`（见 `sprout-app-building` 技能）。

## 选模板流程

1. 查阅目录：先调用 `skill.read({"id":"sprout-widget-design","path":"references/catalog.json"})`，对照各模板的 `scene` 和 `shape` 找出最贴近的一套。
2. 读取源码：再次调用 `skill.read` 打开目标模板的 `path`（如 `templates/storage.html`）。
3. 区分相近模板：
   - 生活类先分清是备选还是已定：查到的班次用 `fares`，多个地点用 `nearby`，商品、酒店或服务并排用 `product-compare`，电影场次用 `showtimes`；已买到的票用 `flight`、`train` 或 `ticket`，已订的住宿用 `stay`。
   - 航班有变动时按状态选 `flight-delay`、`flight-cancel`、`flight-rebook`，中转或多段用 `flight-connection`。火车延误、取消、改签可套用同一模板，换掉图标和术语。
4. 填充真实内容：保留 `<article class="sc-card" data-category="...">`、原有层级及内置类名，将样例里的事实、数值、图表、来源、核对时间以及 `aria-label` 等无障碍说明全部换成真实内容；按呈现事物指定 `data-category`，可选值包括 `data`、`plan`、`money`、`travel`、`life`、`health`、`nature`、`reading`、`weather`。
5. 没有完全贴合的模板时，读取 `references/parts.md`，用 `sc-` 部件自行组合。
6. 创建并嵌入回复：
   - 内联片段用 `widget.create` 的必填参数 `html` 传入。文件版先把成品写入 `workspace/`，再用 `widget.create_from_file` 的必填参数 `path` 指定 .html 或 .htm 文件（相对助理主目录的路径，如 `workspace/a.htm`，或助理主目录内的完整路径），不要直接传技能资源路径。两种方式的 UTF-8 片段都限 1 MiB。
   - 可填写简短标题 `display_text` 和能独立读懂的纯文本 `fallback_text`（均为单行，各限 120 字符），供复制、引用或加载失败时使用。
   - 默认把回执中的 `embed_token` 原样放进正文，每个只放一次（每条消息最多 4 个引用）；仅在需要立即单独发一条卡片消息时设 `present_now: true`。

## 卡片规则

- **正文先给结论**：用一两句回复说明核心结论、推荐或取舍，卡片紧随正文呈现，正文不再重复抄录卡内明细。
- **单卡聚焦单一对象**：一张卡只装一个具体对象，多个彼此独立的对象拆开出卡。
- **信息紧凑直观**：优先放醒目大数字、图表、进度条、路线或时间轴，辅助明细从简；除必须完整展示的正文外，全卡文字控制在 50 字以内，跳过空字段，避免重复。
- **顶栏与标题分工**：顶栏左侧 `sc-kind` 写类别或归属，右侧 `sc-status` 写当前状态，`sc-title` 写明具体对象名称。
- **行动提示与外链分流**：`sc-action` 仅用于标注期限、留意事项或待办，每张卡至多一条，无必要可省去。展示型卡片内部打不开外部网址，不放按钮及外链；导航、预订或商品链接统一留在回复正文。若存在待选后续动作，交给 `chat.create_options` 处理，无需用户抉择时不附选项。
- **来源口径清晰**：在 `sc-source` 中注明数据出处和核对时刻（例如「磁盘工具」「今天 09:42 核对」）。凡属草稿、估算、待确认、预留或未下单的状态均如实写明；横向对比的数据保持计量单位和日期口径一致。
- **数据必须有据**：所有数字、时间、编号、地址和状态必须来自本轮工具结果或用户输入，不编造；缺失项如实说明或省略（地图没有返回评分和营业时间就不写），价格和余票标明查询时间，分母为零时直接显示暂无数据。
- **配图来源安全**：封面图用卡片首个子元素 `sc-cover`，侧边缩略图用 `sc-side` 内的 `sc-thumb`。图片地址仅限稳定公开 HTTPS 链接、小型内联 SVG，或总长不超过 32,768 个字符的图片 data URI；不得使用带临时签名、认证凭据、过期参数或指向本机路径的地址。

## 样式约束

- **复用内置样式**：使用 `sc-` 部件类和 `--sc-*`、`--sprout-widget-*` 变量，不手写硬编码颜色（独立插画 SVG 除外），不复制共享样式表。
- **风格偏好**：有独立视觉设计应用（如插画 SVG、画布场景或自定义样式）时，按「本次要求 > 作品用途和场合 > 风格偏好 > 默认风格」对照用户的视觉偏好，同时保持内置变量和明暗主题可读；修改已有卡片时沿用原卡风格。
- **亮暗主题成立**：前景、背景、边框和图表系列色全部通过主题变量自适应浅色和深色模式，不把背景变量用作文字色；涨跌和警示同步用文字或符号表达，A 股行情按红涨绿跌使用 `sc-rise`、`sc-fall`。
- **不加外层留白或外框**：宿主绘制助理气泡底色，按消息分组裁切圆角，最大宽度 540 px。`.sc-card` 只提供内容内边距，保持根容器透明，不添加外层背景、边框、圆角、外边距或阴影。
- **图表不引外部库**：图表用内置部件（`sc-stack`、`sc-bars`、`sc-track`、`sc-ring`、`sc-columns`、`sc-trend`）或内联 SVG（设 `viewBox` 和 `100%` 宽度），禁止外部脚本、外部样式、外部字体、表单、文件选择、子框架、音视频和网络请求。
- **无脚本可正常显示**：展示类卡片只用 HTML、CSS 和内联 SVG，不写 `<script>`。内容适配窄屏（`min-width: 0`、允许换行），高度不超过 4096 px，长列表在卡内滚动。

## 动画和立体场景

立体模型、粒子或大量运动元素不要用几十个 CSS 3D 节点和滤镜层拼装，改用单个 `<canvas>` 绘制；完整规范和可改用示例见 `references/interactive-canvas.md`。

- 用单块 `<canvas>` 做 WebGL 或按深度排序的 2D 透视投影；WebGL 不可用时提供 2D 或静态画面。立体感来自三维几何、光照、遮挡和近大远小。
- 画布像素分辨率按 `devicePixelRatio` 缩放且上限为 2，随容器尺寸变化同步更新。
- 整张卡片只用一个 `requestAnimationFrame` 循环，按时间差推进并限制单步时长；画面静止时停止循环。卡片离开屏幕时宿主会自动暂停 `requestAnimationFrame` 和 CSS 动画，无需自己处理。
- CSS 动画只用于少量元素，只动 `transform` 和 `opacity`。避免大面积 `blur`、`backdrop-filter` 和多层发光阴影同时运动。
- 遵守 `prefers-reduced-motion`，默认暂停自动动画或减弱动效。

## 手势操作

- 拖拽和点击用 Pointer Events，按下时调用 `setPointerCapture`，并处理 `pointercancel` 清理拖动状态。
- 只需横向拖动的区域设 `touch-action: pan-y`，让上下滑动照常滚动聊天。需要完整接管拖动或双指缩放的区域设 `touch-action: none`，手指在上面滑动时聊天不滚动，周围要留出能滚动聊天的空白或文字。宿主按 `touch-action` 判断手势归属，不靠 `touchmove` 的 `preventDefault`。
- 长按约半秒会由宿主打开回复菜单，卡片不要用长按作为操作。
- 常用控制（自动旋转、开关、复位等）做成看得见的按钮，触控目标至少 44 px。鼠标滚轮始终滚动聊天，缩放用按钮、双指或触控板捏合。

## 交互状态

仅在需要交互试算或持久化用户操作（如计数、勾选、参数切换、视角保存）时加入内联 `<script>`，且无脚本时页面基础内容仍可读：

- 读取初值：`window.sproutWidget.getState(defaults)` 返回状态副本；仅在初始版本为 0 且首次传入完整默认对象时触发持久化。
- 提交更新：`window.sproutWidget.setState(next)` 提交完整的 JSON 对象（上限 64 KiB），不要只传改动字段。拖动过程中只更新画面，松手后再调用一次 `setState`。
- 响应同步：监听 `window` 上的 `sprout-widget-state` 事件，按 `event.detail.state` 重绘界面，重绘回调内不要反向调用 `setState`。
- 禁止依赖 `localStorage`、`sessionStorage` 或 IndexedDB；`fallback_text` 创建后固定，写清控件用途，不要把初始值写成实时结果。

最小交互示例：

```html
<article class="sc-card" data-category="plan">
  <header class="sc-top">
    <span class="sc-kind">每日饮水</span>
    <span class="sc-status" id="s">0 / 8 杯</span>
  </header>
  <div class="sc-row">
    <p class="sc-value"><strong class="sc-number" id="n" aria-live="polite">0</strong><span class="sc-unit">杯</span></p>
    <button type="button" id="add" style="min-height:44px;min-width:44px;border:0;border-radius:12px;padding:0 16px;background:var(--sprout-widget-accent);color:var(--sprout-widget-on-accent)">记一杯</button>
  </div>
</article>
<script>
(() => {
  const bridge = window.sproutWidget;
  const num = document.getElementById("n");
  const status = document.getElementById("s");
  const render = state => {
    const count = state.count ?? 0;
    num.textContent = count;
    status.textContent = count + " / 8 杯";
  };
  render(bridge.getState({ count: 0 }));
  window.addEventListener("sprout-widget-state", e => render(e.detail.state));
  document.getElementById("add").onclick = () => {
    const cur = bridge.getState();
    bridge.setState({ ...cur, count: (cur.count ?? 0) + 1 });
  };
})();
</script>
```

## 修改已有卡片

- 用户要调整刚才的卡片，或引用卡片回复（上下文中会给出 `widget_id`）时，先调用 `widget.read` 读取原卡内容，再用 `widget.revise` 只改需要变动的部分，保留用户已经认可的画面和交互。
- 仅在用户要求全新样式，或原有实现无法支撑新要求（例如平面叠片改成真 3D 画布）时，再用 `widget.create` 重做。

## 完成前检查

发送卡片前逐项核对：
- 画面不为空，首帧就能看出主体。
- 朝向正确，没有上下颠倒或方向相反。
- 主体完整落在卡片内，旋转或缩放时不被裁切。
- 文字和按钮不被图形遮挡。
- 窄屏下不横向溢出，按钮触控区足够大。
- 浅色和深色主题下文字、图标和画布元素都清晰可读。
