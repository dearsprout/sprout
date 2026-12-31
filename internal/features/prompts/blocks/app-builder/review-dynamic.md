# 动态应用规则

待审源码含 `index.html`、`server.js` 和 `state.json`。按内容审查的严重度标准核查以下各项，保留宿主强制约束。

- `mode` 为 `new` 时，不得照搬 `dynamic-base` 粉色便利贴示例风格。
- 读写须经 `window.sproutApp` 和 `server.js` 的 `{ queries, actions }`，输入校验和上限在服务端落地，错误返回可读中文提示，同步或回执不明时不丢失草稿。
- 调用 `ctx.tool.*`、`ctx.inference.complete`、`ctx.agent.spawnTask` 时核对：
  - `capabilities` 声明与 `server.js` 实际调用一致（含 `task` 的 `expectsAction`）；回写动作和定时刷新不调用 `spawnTask`；调用顺序和参数不依赖随机数或执行次数。
  - 打开页面不触发能力调用；执行期间有进行中状态且防重复点按；返回 `failed` 时保留旧数据、反馈失败并支持重试；已返回失败结果的动作重试换新 `actionCallId`，请求中断才沿用原 ID。
  - 需要从外部核实的事实先经 `search` 或 `fetch` 再整理，保留真实出处链接和采集时刻。
  - 简单计算、筛选、排序用普通代码，不用模型做普通计算；`inference` 提供合法 `schema` 且不以模型获取事实；生图有实际用途、单次不超 2 张。用户要求的装饰性生图可以使用。
