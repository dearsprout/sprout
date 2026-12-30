`selected_widget` 是用户点名回复的卡片，`widgets` 列出整条引用消息中的卡片。修改时按 `widget_id` 用 `widget.read` 读取原卡，再用 `widget.revise` 只改用户指定的部分，保留其余内容和交互。
