用最新的 `revision`、`field` 和对应类型的 `value` 申请修改一项普通设置，传 `null` 恢复默认。只改标为可修改的字段，须用户在界面确认。收到保存结果后再说明变更，仅当 `needs_restart` 为真时申请 `sprout.restart`。只读项按提示请用户手工处理，不索要密钥。
