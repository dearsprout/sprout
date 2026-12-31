# 动态应用编写规范

动态应用（`kind: "dynamic"`）由 `index.html`、`server.js` 和 `state.json` 组成，位于 `apps/<build_id>/`。业务状态按应用独立持久化，与页面发布版本解耦。

## 模板索引

目录前缀 `extensions/skills/sprout-app-building/templates/`。模板用来参考结构、读写代码和交互；脚手架 `dynamic-base` 的粉色便利贴只是示例风格，新建时须按主题换掉主色、插图和首屏：

- `dynamic-base`（随手记录）：暖粉纸底圆体，图钉大便利贴输入卡配多色便签墙，空墙贴多色空白便签。
- `progress`（勾选清单）：明蓝 `.sp-poster` 圆体，大百分比配明黄积木格和奖杯插图，空清单留三行虚框首行可点聚焦输入。
- `habit`（习惯打卡，补打、连续天数、15 周热力图）：嫩绿 `.sp-poster` 圆体，成长幼苗插图、七天水位柱和彩色打卡卡，无习惯时铺四块可点花圃空位。
- `ledger`（记账，分类、月份、预算）：暖橘 `.sp-poster` 圆体，总支出配按金额切分的分类插图矩形图，无记录时展示可点分类入口瓷砖。
- `metric`（单一数值趋势，折线、目标线）：青绿 `.sp-poster` 等宽仪表盘，大数字、可点按折线图和统计栏合一，无读数时画带目标线的空白坐标纸。
- `collection`（收藏清单，状态、评分、搜索）：暖纸砖红衬线，不用 `.sp-poster`，木搁板布面书封网格，空架留虚线书位首格可点添加。
- `board`（分阶段计划，截止日期，手机单列、桌面三列）：淡紫 `.sp-poster` 圆体配工具箱插图，三阶段分色列头和卡片顶边，空列留三张空位首张可点新建。
- `flashcards`（间隔复习）：玫红圆体，不用 `.sp-poster`，可翻转叠卡大牌堆配六格间隔盒，空牌堆直接点牌建首卡。
- `reading`（阅读记录）：米纸深绿衬线，不用 `.sp-poster`，纸质借书卡盖日期印章，记录左侧带书签丝带，无记录时下方铺红边横格纸。
- `scoreboard`（四人牌桌计分，按局记分、总分领先、开新场）：绿绒木框圆体，不用 `.sp-poster`，四座围桌配桌心局数牌和六行记分纸，空桌直接点座位入座。
- `public-watch`（最近一份公开资料）：荧光黄绿 `.sp-poster` 等宽雷达屏，卫星插图配编号出处卡，首采前展开全屏旋转雷达。
- `public-brief`（公开资料历史）：旧报纸底报红衬线，不用 `.sp-poster`，报头双线、首字下沉和细线简报流，首采前画报纸头版和双栏横线。
- `scheduled-local`（本地数据定时同步）：钢蓝 `.sp-poster` 等宽看板配收件箱插图，分两组突耳档案夹列表，空组留空档案夹占位。
- `assistant`（后台任务整理回写，`capabilities` 含 `task`）：薄荷绿 `.sp-poster` 圆体，机器人插图摘要区配气泡记录流，无记录时保留双气泡空位并展开横格输入区。

规划阶段先读最接近模板的 `index.html` 和 `server.js`，沿用其读写代码和交互，再按用户原话和本应用风格改主色、插图、首屏、字段和文案；没有接近的从 `dynamic-base` 起步，换掉粉色便利贴风格，不照搬示例文案和数据，不加用户没要的功能。

阅读记录类应用按用户要求或已选材料设置初始 `goalSessions`（默认 8 次）和页面功能；未选模块（四周计划、读后回顾）不擅自加入，记录列表从空开始。

## 页面宿主通信

- `index.html` 以 `<!doctype html>` 和 `<html lang="zh-CN">` 开头，样式和经典 `<script>` 内联同文件，不用 `<script type="module">`；审计和发布解析全部内联脚本，语法错误会导致审计失败。
- 用 `window.sproutApp.version` 读取页面接口版本，用 `ctx.version` 读取脚本接口版本，当前均为 1。
- 所有数据读写和事件订阅经 `window.sproutApp` 完成，禁止请求私有接口或凭据：
  - `query(name, args)`：命名查询，返回 `{ data, revision }`，列表和汇总以回执为准。
  - `action(name, args, actionCallId)`：命名写动作；`newActionId()` 生成唯一 `actionCallId`。
  - `subscribe(callback)`：订阅 `invalidated`、`resync`、`publication_changed`、`theme`。
  - `task(taskId)`：查 `ctx.agent.spawnTask` 发起的后台任务状态（仅声明 `task` 能力时）。

## 服务器函数体

- `server.js` 返回 `{ queries, actions }`；名称小写字母开头，仅含小写字母、数字和下划线。
- `queries` 同步签名 `(ctx, args) => data`，仅有 `state`、`now`，不修改 `state`，不调用能力。
- `actions` 可为 `async (ctx, args)` 或普通函数，返回 `{ state, data, invalidatedQueries }`（省略 `invalidatedQueries` 时重读全部查询）；`ctx` 含 `state`、`now`、`actionCallId` 和已声明能力：
  - `await ctx.tool.search(query, { limit })` → `{ status, results: [{ title, url, snippet }], observedAt }`
  - `await ctx.tool.fetch(url)` → `{ status, title, url, text, observedAt }`
  - `await ctx.tool.generateImage(prompt, { referenceImages })` → `{ status, imageId }`
  - `await ctx.inference.complete("用途名", { prompt, input, schema, images })` → `{ status, data }`
  - `await ctx.agent.spawnTask(message, { expectsAction })` → `{ status, taskId }`
- 能力返回 `status`（`ready`/`failed`），失败附 `reason`（中文短句）和 `code`（`limited`/`quota`/`rejected`/`timeout`/`unavailable`/`invalid`），不抛异常；动作须保留旧数据并反馈失败。
- 单次动作上限：推理 6 次、检索 6 次、读网页 6 次、生图 2 次、后台任务 1 次，总时限 3 分钟；可用 `Promise.all` 并行。
- 动作可能重放，已完成调用直接取回结果；调用顺序和参数只能由 `state`、`args`、`now` 和前置结果决定，不能依赖随机数或执行次数。等待期间不占用你的其他 Sprout 应用。
- 业务校验和上限在动作内落地，失败保持原 `state` 并返回 `{ data: { error: "中文提示" }, state }`。表单约束与服务端一致，空提交在对应 `.sp-field` 提示。
- 简单计算、筛选、排序用普通代码，不调用模型。不能读取邮箱、日历等私人数据，不能在主机执行代码，不能得到密钥。

## 状态同步和异常处理

- 页面用最新查询渲染已保存数据，内存只放草稿和进行中状态；用递增请求号和 `revision` 丢弃过期查询。
- 打开页面不触发能力调用，仅在用户点按或定时刷新时调用；动作执行期间显示进行中状态、禁止重复点按，失败保留旧数据和参数并支持重试：请求中断沿用原 `actionCallId`，动作已返回失败结果则换新 ID。
- `invalidated` 按 `queries` 重读，`resync` 重读当前展示数据；局部更新保留输入焦点、草稿和滚动位置。`publication_changed` 时提示新版并保留草稿，待用户确认载入。
- 新提交用 `newActionId()` 生成一次 `actionCallId` 并暂存；回执不明时保留草稿和原 `actionCallId` 供重试，靠服务端幂等防重；`app_state_changed` 时重读最新状态并保留草稿。

## 时间语义

- 区分事件时刻（带明确日期或 IANA 时区，按事件语境展示）和创建更新时刻（按本地时间格式化）。仅业务内容实际变化时写入宿主 `now`，无变化保留原时间戳。
