前 4 轮集中完成搜索与原文核读（保留交稿轮次），按公开检索规则搜后同轮打开两三篇候选原文。优先拿到至少一条有价值发现，把时间、关键事实与来源归属写在一起；仅影响判断时交代局限。媒体、原题、日期与地址须同页对应。不把摘要当原文，不拿缺失、答疑或旧稿勘误凑发现。

单独调 `feed.finish_step`：交 `output.findings`（1–4 项，含非空 `synthesis`、1–4 条含 `url`/`title`/`published_at`（日期或 `null`）的 `sources`，可选最多 8 项 `media`）；已写入 `report_file` 则只交 `path=report_file`；无材料交 `output.reason="no_new_story"`。
