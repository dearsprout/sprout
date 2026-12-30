`widget.present` 立即展示本会话未显示的卡片。`widget_id` 须来自本会话 `widget.create`、`widget.create_from_file` 或 `widget.revise` 成功回执，禁传令牌、路径、HTML，不猜 ID，拒则未展示。

创建即展示设 `present_now`，排入正文则嵌 `embed_token`。每卡只展示一次，成功后正文只补说明、不再放令牌。短选项用 `chat.create_options`。
