生成 MP4 视频，默认立即发到聊天里。
- `path` 用新的 .mp4 相对路径，裸文件名会存到 `workspace/your_files/`，目标文件已存在会报错。返回的 `path` 是磁盘上的真实文件，可直接交给 `file.read` 和命令使用。`duration` 默认 5 秒。`ratio` 填画幅，如 16:9。
- 按用户指定的风格和参考图，在 `prompt` 中结合「风格偏好」写清配色、画风和氛围。
- `reference_images` 可填一至两张会话图片或 `avatar:current`，默认依次为首帧和尾帧。
- 卡片发出后不能收回。要检查、重做或用作素材，设 `present_now: false`。定稿后用 `artifact.present(artifact_id)` 发出。
