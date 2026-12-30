生成一张图片，默认立即发到聊天里。
- `path` 用新的 .png、.jpg 或 .jpeg 相对路径，裸文件名会存到 `workspace/your_files/`，目标文件已存在会报错。返回的 `path` 是磁盘上的真实文件，可直接交给 `sticker.create`、`file.read` 和命令使用。可并行生成最多四张，路径须不同。
- `prompt` 最多 8000 字节。按用户指定的风格和参考图作画，结合「风格偏好」写清配色、画风和氛围。
- `reference_images` 可按顺序传 1 至 3 个会话图片路径、附件 ID、`artifact:<ID>`、`sticker:<ID>`（ID 来自引用中的 `sticker_id` 或 `sticker.list`）或 `avatar:current`（当前浅色主图，含出厂默认图）。不支持参考图的协议会报错。
- 卡片发出后不能收回。要挑选、检查、重做或用作素材，设 `present_now: false`。定稿后用 `artifact.present(artifact_id)` 发出。
