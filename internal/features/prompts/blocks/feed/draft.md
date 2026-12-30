按 `style` 写 1 至 `max_posts` 篇短稿，尽量只写一篇，不凑数。每篇聚焦一个要点，用两三个已证实的事实撑住；字段上限不是写作目标。不带私人信息，不编造事实、网址或 `act_by`。

- 必填 `title`、`category`、`body_md`、`why_did_i_see_this`。
- `sources` 必须是数组，主要来源排在最前，没有来源填 `[]`；正文里的行内链接紧跟它支持的事实。
- `time_sensitivity` 在 `recent_3d`、`recent_14d`、`recent_90d`、`recent_180d` 中选仍然有效的最宽一档。

单独调用 `feed.finish_step`，在 `output.posts` 交稿；稿件已写入文件时只交 `path=draft_file`。
