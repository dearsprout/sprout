# 公开资料追踪样例

用于持续追踪单个公开主题、在页面仅展示最近一份有出处摘要的动态应用样例，包含 [页面](index.html) 和 [服务器程序](server.js)。

## 页面结构和风格

- **视觉风格**：`<body class="sp-tinted">` 设主色 `--seed: #d9f24b`（荧光黄绿）和底色 `--paper: #a9b86a`，`.sp-page.is-mono` 等宽标题和编号。
- **主视觉和布局**：首屏为荧光黄绿 `.sp-poster` 雷达监测海报，含深底采集状态胶囊（成功用 `.is-success`、失败或不可用用 `.is-warning`）和卫星天线插图（`sprout-icon:satellite_antenna`）。采集到结果后，右上保留同心圆波纹，海报内展示大号摘要正文，下方列出以 `01`、`02` 等宽编号的出处卡片（展示标题和可选取复制的纯文本网址）；首次成功采集前，海报进入等待态（`data-waiting`）撑满首屏高度，居中展开十字线、同心圆和缓慢旋转的扫描扇形雷达，正中放放大版卫星天线插图，底部显示等待采集提示，出处区隐藏。页面为只读展示，由通用读写段（见 `dynamic-base`）订阅更新并自动重读，仅读取失败时在顶部 `.sp-notice` 显示可点击的「重试」按钮。

## 查询动作契约

| 类型 | 名称 | 参数说明 | 返回结果 |
| --- | --- | --- | --- |
| 查询 | `latest` | `{}` | `{ latest, status }`；首次成功运行前 `latest` 为 `null`、`status` 为 `"waiting"`。 |
| 动作 | `refresh_sources` | `{}` | `async` 动作；经 `ctx.tool.search`、`ctx.tool.fetch` 采集公开主题，交 `ctx.inference.complete` 按 schema 整理摘要并保留真实出处链接和 `observedAt`。成功时保存 `{ summary, citations, observedAt }`；任一步返回 `failed` 时记录失败状态和原因，保留上次有出处的数据和采集时刻。 |

## 搭建排期方式

1. 主对话明确用户要追踪的公开主题和刷新频率后，调用 `app.build`（`kind: "dynamic"`），在 `refresh` 参数中写清公开主题和排期要求。
2. 后台搭建子智能体在 `app_builder.finalize_plan` 声明 `capabilities: [{"action":"refresh_sources","uses":["search","fetch","inference"]}]`（不读网页时可省 `fetch`）。检索词仅放公开话题，严禁夹带用户私人资料、对话原文或凭据。
3. 发布完成后，使用 `app.inspect` 核对当前发布版本和 `refresh_sources` 动作，按用户明确要求调用 `app.schedule_refresh` 安排一次性或周期静默刷新（关闭页面仍由宿主按期运行）。
4. 若用户明确要求在聊天中收到变化汇报，另行调用 `app.schedule_task` 绑定 `latest` 查询、投递目标和提醒条件，依据 `latest.status` 和 `latest.latest.observedAt` 区分当前资料和历史旧资料。

## 来源时效说明

- 公开检索通过宿主启用的内置或自定义搜索来源执行，摘要仅反映采集时刻的公开信息。
- 涉及价格、榜单或实时行情时，界面同时展示出处、币种、采集时刻和适用条件，保留完整可核对的来源网址。
