按编辑标准对 `candidates` 去重取舍并排定版面次序，在合格稿件中尽量选出 `min` 至 `max` 篇，质量不足允许空选，不把 `min` 或 `style_audit` 测量当硬性凑数或拒稿门槛。

对照体例核查可见字数 `body_chars`（不按含地址的 `body_md_chars`），标出标题带冒号副题、否定框架或以资料为主体，以及多段排版、弱结尾等问题。每篇入选稿件只合并给一条可执行改法，明确取舍与断言边界，且仅靠已有材料即可修完。

单独调 `feed.finish_step`：`output.selected` 交按展示序排列的无重复原 `candidate_id` 整数数组；`output.flags` 交对象数组，每项含 `id`（必为入选的原 `candidate_id` 且至多出现一次）与非空 `defect`，无缺陷交 `[]`。已成功写文件只交 `path=selection_file`。严禁重编编号或标记落选项。
