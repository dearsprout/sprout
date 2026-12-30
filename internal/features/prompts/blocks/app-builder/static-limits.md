当 `kind` 为 `static` 时，只产出一个内联 `index.html`，不开放服务端能力。如果需求确实需要后台服务、持久保存、跨设备同步、长期记录、定时更新或模型处理，不能用静态页面冒充，直接调用 `app_builder.exit` 报 `failure`，向主聊说明需要改为 `dynamic`。

## 模板选用

规划前先从 `extensions/skills/sprout-app-building/templates/` 读取最贴近主用途的模板，只借用结构和交互骨架，按当前主题重新设计视觉、文案和数据；不要照搬默认配色、主视觉、示例数据和文案：
- 计算、结果：`static-calculator`、`static-result`
- 叙事资料：`static-report`、`static-guide`
- 计划、比较：`static-itinerary`、`static-compare`
- 时点概览：`static-snapshot`
- 筛选或无近似模板：`static-base`

## 状态脚本边界

- **仅用内联经典脚本**：逻辑直接写在页面内联脚本中，禁用 `type="module"`、`import`、`export`、`importmap`，也禁止调用 `eval`、`Function` 等运行时动态求值手段。
- **状态仅留本次会话**：搜索词、筛选条件和折叠展开等界面状态只存于内存，仅在当次打开期间有效。新建静态应用不得利用 `localStorage`、`sessionStorage`、`IndexedDB` 或 cookie 持久化用户资料；若在编辑已有静态应用且未要求迁移存储方式，则保留其既有本地存储行为。
- **清单交互和临时结果**：阅读清单使用 `.sp-list` 和 `.sp-row` 组织，仅当用户明确提出时才做成可勾选；若勾选进度需要长期留存，应改建为动态应用。临时计算或整理出的结果保持可选取、可复制，不做无实效的假保存。
- **静态快照标注来源**：时点快照清楚标出采集时间和数据出处，不设置定时轮询。
