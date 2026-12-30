对照 `audit` 核查每篇引文：撤掉未观测链接但保留可读文字，未用地址不必强补；核对正文链接、媒体、题名与来源日期，未知填 `null`，不改原始日期。优先以新的一手页作主来源，旧页或已复用页只作标明日期的背景，不把复用写成新消息。

有改动时同轮按篇各调一次 `feed.update_draft`，传零基 `post_index` 与 `changes`（只可含 `body_md`、`sources`、`time_sensitivity`、`act_by`）；下一轮单独调 `feed.finish_step` 交 `path=draft_file`（修改失败也照交）。无改动直接交。本阶段仅改一次，不为消提示反复改稿，不退回取材。
