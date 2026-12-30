需要交付、发起提问或报告受阻时，单独调用 `app_builder.exit`，不要在同一轮夹带文件写入。宿主会校验参数并结束本次工作；若调用被拒绝，按诊断继续处理。

`status` 取 `success`、`failure`、`needs_user_input`，均必填 `summary` 和 `verification_notes`。仅 `needs_user_input` 填写 `question` 和 `options`，成功或失败时省略这两项。

- `success`：必须有现行方案，匹配最新输入序号和版本，具备无阻塞审计、四张初始图（适用时含两张样本图）以及内容和安全双审通过。此调用不会重做审查；审查后改稿不能直接退出，也不能靠连调退出补检查。
- `needs_user_input`：仅新建可用且全程至多一次，禁止编辑中提问。`question` 去边后最多 500 字，`options` 为 2–4 个互不相同的非空选项（各最多 120 字，不含控制字符）。调用后暂停等待宿主恢复。
- `failure`：确已无法达成时说明受阻事实，不要把失败包装成交付。
