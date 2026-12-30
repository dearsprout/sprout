# 资料待同步清单样例

用于本应用录入待同步资料、并支持手动或定时静默同步到正式清单的动态应用样例，包含 [页面](index.html) 和 [服务器程序](server.js)。

## 页面结构和风格

- **视觉风格**：`<body class="sp-tinted">` 设主色 `--seed: #4d6b8a`（钢蓝）和底色 `--paper: #9db4c9`，`.sp-page.is-mono` 等宽标题和数字。
- **主视觉和布局**：首屏为钢蓝 `.sp-poster` 看板海报，展示超大待同步条数（`.sp-figure`）、右上收件箱插图（`sprout-icon:inbox_tray`）、上次同步时间和可点击的「立即同步」通栏主按钮，同步结果和错误重试通过顶部 `.sp-notice` 反馈。中部是方角资料名称输入框加 `.sp-button.is-secondary.is-icon` 添加按钮；下方「待同步」（暖黄底）和「已同步」（钢蓝淡底）两组左上带突耳标签的档案夹卡片始终可见，有资料时列出名称和创建时间，为空时各自展示一张内露白纸边的空档案夹占位卡（「新添加的资料放在这里」和「同步完成后移到这里」）。无数据时可直接在中部输入框输入资料名并点 `+` 添加，或点击首屏「立即同步」。

## 查询动作契约

| 类型 | 名称 | 参数说明 | 返回结果 |
| --- | --- | --- | --- |
| 查询 | `list_records` | `{}` | `{ pending, records, lastSyncedAt }`；从未同步时 `lastSyncedAt` 为 `null`。 |
| 动作 | `record_entry` | `{"title":"周会纪要"}` | 校验标题 1 至 80 字符，样例总上限 100 条；以 `actionCallId` 为稳定 ID，记录 `createdAt: now`。 |
| 动作 | `sync_records` | `{}` | 将 `pending` 移入 `records` 并返回 `{ synced }`；有新同步条目时记录 `lastSyncedAt: now`，空同步保持原时间不变。 |

## 搭建排期方式

1. 主对话收到此类需求时，调用 `app.build`（`kind: "dynamic"`），在 `refresh` 参数中写明用户的同步时间或周期要求，由后台搭建子智能体完成源码制作、审计检查和内容安全审查。
2. 应用发布完成后，使用 `app.inspect` 核对当前发布版本、动作 `sync_records` 和查询 `list_records`。
3. 仅在用户明确要求定时执行时登记 `app.schedule_refresh`：
   - 一次性同步填写带时区的 RFC3339 `at`：

```json
{
  "app_id": "发布后的应用 ID",
  "version": "当前发布版本",
  "action": "sync_records",
  "args_json": "{}",
  "at": "用户选定的带时区时刻"
}
```

   - 周期同步（例如每天 `09:00`、`Asia/Shanghai`）改为传 `"expression": "0 9 * * *"` 和 `"zone": "Asia/Shanghai"`；若用户限定总运行次数，补充正整数 `max_runs`。
4. 若用户另外明确要求在聊天中收到进展提醒，另行调用 `app.schedule_task` 绑定查询 `list_records`、检查指令和投递目标（`current` 或 `primary`），有限次周期执行同样填写 `max_runs`。

## 状态保护细节

- 页面沿用动态模板通用读写段（见 `dynamic-base`）：手动录入或同步遇回执不明时保留草稿、原调用 ID 和原参数供重试；读取失败时保留已读回的清单内容。
- 静默刷新仅更新应用状态，失败保留上次同步数据和时间戳，实际运行记录由宿主排期历史留存（可经 `GET /api/v1/apps/{id}/dynamic/schedules/{schedule}/runs` 核对）。
- 应用发布新版后，重新核对版本和已有排期，再按用户意图决定是否更新计划。
