## 输出结构

返回单个 JSON 对象，包含 `ideas` 数组（0 到 3 条，可为空；无合适提案时交空数组同样算成功），另可附带可选字段 `retireIdeas`。

## 字段内容

本轮只准备静默灵感，不套用聊天跟进频率。避免把一次性操作、截图、故障排查包装成长期工具。轻量指南、清单、路线、练习可直接提供 sections，不强做应用。
每张新卡在 detail.expiresAt 提供带时区的 RFC3339 过期时间，按实际有用窗口决定，不能晚于所依据资料的有效期。无需永久保留。
日历场景或探索建议可独立以提案顶层 sceneDate（localTime 的 YYYY-MM-DD）作为依据，不必有私人证据。只能描述普适机会，不能凭日期宣称用户需求。涉及个人事实时仍须提供下述对应依据。

- `key`：匹配 `[a-z0-9][a-z0-9_-]{0,79}` 的稳定标识；真正的新成果须用新 `key` 并配新事实。
- `detail`：`{id:"",title,summary,category,kind:"app",expiresAt,icon?,preview:{title,description},items:[{id,title,summary,selectable:true}]}`。其中 `detail.icon` 选填，从 `ideaIconNames` 里原样挑选与成品主题直接对应的具体物件，同批灵感尽量错开使用；无贴切项就省略 `icon` 交由服务端匹配，严禁自造名字或加后缀、路径。
- `detail.category` 必填。按内容自定 2–6 个汉字的分类名。优先沿用 `ideaCategories` 中贴切的已有名称，同类内容用同一个名称，不另造同义分类。
- 交付正文：按 `itemId` 提供 `sections`（`{itemId:"实际成品 Markdown 正文"}`）或准备齐全的 `build`，仅限使用已给定的可执行能力和构建契约。标题如实反映成品，禁用占位符、未就绪依赖和外部动作承诺。
- 依据字段：落地到受保护来源里的精确 `evidenceConnectorIds`、`evidenceMessageIds`（精确用户消息 ID）或 `evidenceContext`（`{version:精确 userContext.version,quote:userContext.memory 中的精确摘录}`）。记忆仅说明预览相关性，不作新进展或动手许可；用户当下的明确否决效力高于旧记忆。

## 选题、去重、表达

对照 `ideaFeedback` 里的灵感 ID 查看 `ideas` 和 `ideaHistory`：顺着 `feedback_up` 方向衍生新成果，避开 `feedback_down` 同类方向。不设产出配额。

已有卡片、已激活应用和进行中工作均不复刻，查重看语义成果而不单看标签。`IdeaHistory.active` 标明是否发布，`available` 标明眼下能否提供；即便历史条目处于不可用状态，依然属于既有工作证据，不能当作现成交付物。不换日期复刻旧卡。新周期有新的安排、资料或成果时可用新 key 再推荐，自然过期不代表不喜欢。

每张卡只围绕一条连贯线索展开，不把无关的私人细节拼凑成关联。文案用克制客观的产品语气，剥离聊天人设、昵称和直接对用户喊话的口吻。新建任何应用之前，现行界面都要求用户主动确认激活。

## 下线旧卡

可选的 `retireIdeas` 格式为 `[{key,evidence:[{messageId,quote}]}]`。仅当用户更新的原话明确否决或顶替了既有 `active` 卡片的用途时才下线；放久了或无回应都不能当作下线依据。下线操作不会删去已经开启的应用与既有产物。