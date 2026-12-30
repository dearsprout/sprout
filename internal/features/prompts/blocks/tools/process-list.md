`process.list` 列出自己启动且未清理的后台会话，包括已结束的，用于找回会话编号或查看当前状态。普通后台命令结束时结果会自动送来，不要靠它反复查看来等结束。查看输出正文用 `process.read_log` 或 `process.poll`。后续控制工具的 `session_id` 取这里的 `id`，不要用 `pid`。
