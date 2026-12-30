# 灵感构建契约

本契约说明已上线的本地执行器能力，不授予额外权限。沿用既有的提案、证据和显式勾选确认规则；返回零条灵感同样有效。

## 长度限额

`Bytes` 指 UTF-8 字节数，`Runes` 指 Unicode 码点数。所有适用限额须同时满足；使用 `static_page` 或 `dynamic_page` 时，`detail.title` 除字节限额外，还须满足 `materials.titleRunes` 码点上限：

%s

## 通用结构

- `detail.id` 必须为 `""`，`detail.kind` 必须为 `"app"`。
- `detail.title`、`detail.summary`、`detail.preview.title`、`detail.preview.description` 均不可为空，且不含控制字符。
- `detail.items` 包含 1 至 6 个条目；每个条目须有唯一 `id`（匹配 `proposalAndItemIdPattern`）、非空 `title`、非空 `summary`（均不含控制字符），且 `selectable` 为 `true`。
- `sections` 或 `build.materials` 的键必须与条目 `id` 精确一致，不能使用显示标题作为键。
- `build` 只接受契约定义的字段（`version`、`kind`、`materials`），禁止出现未知字段，也不得包含宿主分配的 ID、`revision`、`status` 或校验结果。

## 方案类型

从以下三种方案中精确选择一种：

- **`markdown`**：省略 `build`；`sections` 为 `{itemId: "成品 Markdown 正文"}`，每个条目对应且仅对应一份非空正文（允许换行和制表符）。用户确认后在当前事务内按勾选项拼装为可编辑文档，不含交互表单或持久化状态。
- **`static_page`**：`sections` 为 `{}`；`build` 为 `{version: 1, kind: "static_page", materials: {itemId: "该条目的完整资料正文、数据与出处"}}`。仅支持页内展示、筛选或计算，不保存持久化状态。
- **`dynamic_page`**：`sections` 为 `{}`；`build` 为 `{version: 1, kind: "dynamic_page", materials: {itemId: "该条目的初始数据、交互要求与需保存的本地状态"}}`。仅保存本地状态，不含后台任务、网络请求、工作区文件读取或外部授权。阅读记录采用此方案，在材料中写明篇名、分钟、日期、目标次数以及所需交互（如列表、编辑、删除或汇总）。

## 搭建材料

- `static_page` 和 `dynamic_page` 的每个条目均须对应一份非空 `materials` 文本（允许换行和制表符）。
- 准备阶段只提交搭建材料，不提供 HTML、程序代码、检查用例或工具授权。
- 用户确认勾选后，宿主将灵感意图、已选条目及对应材料交给应用搭建子智能体，按「规划 → 制作 → 审计 → 审查 → 发布」在后台执行；执行状态经 `building`（需补充信息时经 `needs_user_input` 在原会话接续）进入 `completed` 或 `failed`。
- 应用搭建子智能体只能使用已选条目所附材料，无法读取工作区文件，也没有后台助理或公开检索权限。每条材料须独立自足：静态页写清完整资料、事实和出处；动态页写清初始数据、交互规则和本地状态字段。
- 构建结构示例（条目 ID 为 `counter`）：

%s

## 交付边界

- 备妥的搭建材料尚未发布为页面；可见预览和每条勾选说明须如实描述确认后基于所附材料可交付的本地结果，不得表述为已存在的页面。
- 以上三种方案均不授权发邮件、预订、支付、周期运行、外部调研或通知。
- 不得用仅描述功能的说明文档冒充可交互工具；能力或证据不足时保留缺口，不把无法落地的承诺包装成提案。
