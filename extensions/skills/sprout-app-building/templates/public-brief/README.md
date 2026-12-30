# 公开简报样例

用于按固定节奏持续追踪公开主题并逐次留存多份历史简报的动态应用样例（例如每隔五分钟整理一条简报，运行三次后停止），包含 [页面](index.html) 和 [服务器程序](server.js)。

## 页面结构和风格

- **视觉风格**：`<body class="sp-tinted">` 设主色 `--seed: #b3261e`（报红）和纸底 `--paper: #cbb994`（旧报纸米色），`.sp-page.is-serif` 衬线标题和正文，不使用 `.sp-poster`。
- **主视觉和布局**：顶部为报纸头版风格的大号居中报头、双底线分隔和带状态圆点的最近尝试状态行（成功用 `.is-success`，失败或不可用用 `.is-warning`）。有简报时，历史简报按时间倒序以细横线分隔排列，最新一条放大字号并配报红首字下沉，每条含报红采集时刻、衬线摘要正文以及可展开的 `.sp-disclosure` 来源网址列表（刷新时保留展开状态）；尚未采集到简报时，首屏直接画出报纸头版布局：大标题「头版留给第一份简报」、半色调网点框内嵌 `sprout-icon:newspaper` 插图（`aria-hidden="true"`）、导语说明以及底部双栏 `.sp-ruled` 横线占位（`aria-hidden="true"`）。页面为只读展示，仅读取失败时在顶部 `.sp-notice` 显示可点击的「重试」按钮。

## 查询动作契约

| 类型 | 名称 | 参数说明 | 返回结果 |
| --- | --- | --- | --- |
| 查询 | `list_briefs` | `{}` | `{ briefs, lastAttempt }`，分别返回历史简报数组和最近一次尝试状态。 |
| 动作 | `refresh_sources` | `{}` | `async` 动作；经 `ctx.tool.search`、`ctx.tool.fetch` 检索并读取公开主题，再交 `ctx.inference.complete` 按 schema 整理摘要并保留真实 `http(s)` 出处链接和 `observedAt`。成功时按 `actionCallId` 幂等追加独立简报；任一步失败或无有效出处时记录 `lastAttempt` 并保留全部历史简报，不补写占位条目。 |

## 搭建排期方式

1. 主对话确认用户的公开主题、时区、频率和运行次数上限后，调用 `app.build`（`kind: "dynamic"`），将频率和上限写入 `refresh` 参数。
2. 后台搭建子智能体在 `app_builder.finalize_plan` 声明 `capabilities: [{"action":"refresh_sources","uses":["search","fetch","inference"]}]`（不读网页时可省 `fetch`）；检索主题只包含公开内容，不混入私人记录、对话原文或凭据。
3. 发布完成后，通过 `app.inspect` 核对当前发布版本、`refresh_sources` 动作和 `list_briefs` 查询，再按用户要求调用 `app.schedule_refresh` 登记带次数上限的静默周期排期：

```json
{
  "app_id": "发布后的应用 ID",
  "version": "当前发布版本",
  "action": "refresh_sources",
  "args_json": "{}",
  "expression": "*/5 * * * *",
  "zone": "Asia/Shanghai",
  "max_runs": 3
}
```

4. `max_runs` 限制的是宿主接纳的自动触发总次数，页面最终简报数取决于实际有可靠来源的成功次数；若服务不支持 `max_runs`，不得改用无上限循环替代。

## 状态核对机制

- 页面沿用动态模板通用读写段（见 `dynamic-base`），订阅服务端更新自动重读 `list_briefs`，读取失败时通过 `.sp-notice` 重试；定时执行历史可通过 `GET /api/v1/apps/{id}/dynamic/schedules/{schedule}/runs` 核对。
- 编辑升级应用时保留应用 ID 以及 `briefs`、`lastAttempt` 的存储结构；发布新版后核对旧计划和剩余授权次数，再按用户意图决定是否续排。
- 静默计划只刷新应用数据；用户明确要求按时回报进展时，另行使用 `app.schedule_task` 指定投递目标并结合 `lastAttempt` 和最新简报判断是否推送。
