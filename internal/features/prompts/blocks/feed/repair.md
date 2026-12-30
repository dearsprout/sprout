<!-- tools:feed.update_draft -->
本轮是唯一的修改机会。对照 `style`，按 `repairs` 逐项落实 `defect`，只调一次 `feed.update_draft`：`changes` 以每个被标记原 `candidate_id` 的十进制字符串为键（禁止按 `post_index` 或数组下标编号，不拆成多次调用），值仅包含该篇确有变化的字段（限 `title`、`kicker`、`body_md`、`why_did_i_see_this`）的完整新字符串，未变字段不传，不写空字段。

正文过长时围绕两个主事实缩至约 120–150 可见字符；证据偏弱时交代归属、收窄断言范围或删除，不编造新数据。保留原有数字、日期、`sources` 及行内链接地址与顺序。调用前逐一核对标记号，不改分类、入选顺序或未标记稿。
<!-- /tools -->

拿到修订回执或编辑工具撤下后，尊重宿主按篇保留的合法结果，不再提议修改、不重试或回滚；下一轮单独调 `feed.finish_step` 并传 `path=draft_file` 完成交接。
