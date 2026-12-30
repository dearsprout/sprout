依据本次时间基准 `observedAt` 和待复查的 `records`（每批至多 12 项，含 `id`、`source`、`status`、`body`、`summary`、`recent`、`followUpAt` 及原有关注信息），刷新列表展示字段。

只输出单个 JSON 对象，内含 `reviews` 数组，输入中的每个原 `id` 必须出现恰好一次，不得重复或遗漏：
- `source` 为 `user_goal`：只输出 `id` 和非空 `summary`。
- `source` 为 `assistant_tracking`：输出 `id`、非空 `summary`、`attentionKind`、可空 `nextDueAt`。

## 字段规则

- **本人期限 `nextDueAt`**：仅在本人仍承担有据可查的到期日时填写带时区 RFC3339 时间，相对时间表述按 `observedAt` 换算；期限已作废、不明确或不适用时填 `null`。绝不把内部私查 `followUpAt` 混作本人期限，也不改状态、不补造时间。
- **关注等级 `attentionKind`**：遵循归账公共准则，从 `user_action_required`、`new_information`、`does_not_need_attention` 中三选一。
  - 建项约一天内尚无实质新变化、旧信息已被新情况顶替、单纯往后推迟，或用户本人早已知晓的动作，都不标 `new_information`；`followUpAt` 到点仅用来触发本轮内部复查，不代表冒出了新成果，也不是催促用户的理由。
  - 只要下一步仍卡在本人决策或动手，哪怕没有明确截止日期，也维持 `user_action_required`。
- **列表摘要 `summary`**：优先用最新有效事实来写；原有副标题若依然准确可沿用，失准的相对倒计时须对照 `observedAt` 重算。
