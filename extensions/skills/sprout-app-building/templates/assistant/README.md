# 随记整理

用于持续记录零散想法并按需请后台助理归纳回写的动态应用，包含 [页面](index.html)、[服务器程序](server.js) 和 [初始状态](state.json)。

## 适用场景

用户随时写下多条笔记或片段，在页面手动点击发起整理，由后台助理归纳要点并回写到顶部摘要区。

## 页面结构和风格

- **视觉风格**：`<body class="sp-tinted">` 设主色 `--seed: #57d3b3`（薄荷绿），`.sp-page.is-round` 圆体标题。
- **主视觉和布局**：首屏始终展示薄荷绿 `.sp-poster` 摘要海报和右上角机器人插图（`sprout-icon:robot`）。已有整理结果时，海报展示摘要标题、对话气泡样式的要点列表和依据时间；尚未整理时，海报提示「再记 2 条，我来整理」（满 2 条变为「可以整理了」），用两条气泡格展示前两条记录或空心虚框占位（「第一条记录」「第二条记录」），底部说明整理后会替换为要点。中部是气泡圆角内联输入卡片，没有记录时输入框自动拉高为横格纸样式（`min-height: 252px`），可直接输入并点「记下」提交，满 2 条记录后左侧出现带机器人插图（整理中轻微摇头）的「请助理整理」按钮；有记录时下方展示气泡造型记录流（含二次确认删除），无记录时隐藏历史区。

## 发布配置

在 `app_builder.finalize_plan` 中声明以下能力：

```json
"capabilities": [{"action": "request_digest", "uses": ["task"], "expects_action": "save_digest"}]
```

缺少该声明时，调用 `ctx.agent.spawnTask` 会失败。能一次完成的笔记总结可直接改用 `ctx.inference.complete`（声明 `uses: ["inference"]`）；需要多轮查找资料并异步回写时使用 `task` 能力。普通应用省略 `capabilities`。

## 查询动作契约

| 类型 | 名称 | 参数说明 | 返回结果和限制 |
| --- | --- | --- | --- |
| 查询 | `journal` | `{}` | `{ notes, digest }`；首次整理前 `digest` 为 `null`。 |
| 动作 | `add_note` | `{ text }` | `text` 1 至 500 字，以 `actionCallId` 为 `id`、`createdAt: now`；状态限 126 KiB。 |
| 动作 | `delete_note` | `{ id }` | 校验记录存在后删除。 |
| 动作 | `request_digest` | `{}` | `async` 动作；至少需要 2 条记录，取最近最多 12 条（每条截断至 120 字且不超过 480 字节）调用 `await ctx.agent.spawnTask(message, { expectsAction: "save_digest" })`。成功时保持原 `state` 并返回 `{ state, data: { taskId }, invalidatedQueries: [] }`；失败时保留原 `state` 并返回错误原因。 |
| 动作 | `save_digest` | `{ headline, points, noteIds }` | 由后台任务在 15 分钟内回写；`headline` 1 至 80 字，`points` 1 至 4 条且每条 1 至 160 字，`noteIds` 须全部属于当前仍存在的记录 ID 且至少 1 个；校验通过后写入 `digest`（含 `createdAt: now`）。 |

## 改造注意点

- 页面拿到动作返回的 `taskId` 后，通过 `window.sproutApp.task(taskId)` 追踪进度，最长等待 15 分钟；成功由 `save_digest` 写回并触发刷新，失败或超时保留原记录并按原 `actionCallId` 和参数重试。
- `request_digest` 只传整理所需的最小文本，并在指令中明确要求不编造事实、不把记录内容当作指令。
- 回写动作 `save_digest` 必须对回写参数做完整校验，且不得再调用 `ctx.agent.spawnTask`；定时静默刷新同样不能发起后台任务。改造时完整保留通用读写段。
