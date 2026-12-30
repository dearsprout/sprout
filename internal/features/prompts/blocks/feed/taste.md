对照 `style` 体例复查 `drafts` 中读者实际看到的短稿，不要重读已注入原稿。检查标题主体、句式、段落、强调与末句，以可见字数 `body_chars`（不看含地址的 `body_md_chars`）判断长度：超过 200 可见字符时先删弱事实，争取压到 120–150。不要把 `style_audit` 测量当拒稿依据。

润色时保留原有事实、数字、日期、必要限制以及每个链接的完整地址与相对顺序，不动 `sources`。

有改动时同轮按篇各调一次 `feed.update_draft`，传零基 `post_index` 与 `changes`（仅含 `title`、`kicker`、`body_md`、`why_did_i_see_this` 的完整新字符串，不得使用终审批量参数）；下一轮单独调 `feed.finish_step` 交 `path=draft_file`（修改失败也照交）。无改动直接交。本阶段仅一次修改机会。
