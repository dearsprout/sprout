补充 `opportunities` 数组，最多 3 项，收录用户已办了一部分、剩余部分仍有价值的事。

先扣除用户自己办完的部分；已知事实只在影响新决定时简短提到，不当提醒或成绩单重复。`text` 直接给出现在就能用的剩余结果，保留原有范围和不确定之处，不只承诺以后再做。用户已明确拒绝、没有新增价值、眼下准备不出来或与现有卡片重复时，不提。不修改卡片承诺，不假定卡片已启用，不推断新的承诺。

每项字段：
- `key`：唯一稳定键。
- `kind`：`heads_up`、`offer` 或 `follow_up`；`follow_up` 必须引用用户原话。
- `text`、`reason`：给用户的内容，以及提出的理由。
- `evidence`：`{messageId, quote}` 数组；可另附 `evidenceSourceIds`、`evidenceConnectorIds`。
- `expiresAt`：带时区时间，晚于起点且不超过起点后 24 小时。
- `notBefore`（可选）：带时区的最早时间，在观察时刻起 7 天内。