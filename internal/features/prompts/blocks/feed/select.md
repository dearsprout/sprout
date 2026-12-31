按编辑标准对 `candidates` 去重排序。读者明确指定的篇数优先，最多 `max` 篇。质量不足可空选，`style_audit` 仅作修改参考。
对照 `recent` 和阅读偏好选择独立且有价值的稿件，同一事件只留一稿。兴趣明确时，同一领域的不同进展可以一起入选。

对照体例核查可见字数 `body_chars`（不按含地址的 `body_md_chars`），标出标题带冒号副题、否定框架或以资料为主体，以及多段排版、弱结尾等问题。每篇入选稿件只合并给一条可执行改法，明确取舍与断言边界，且仅靠已有材料即可修完。

单独调 `feed.finish_step`：`output.selected` 交按展示序排列的无重复原 `candidate_id` 整数数组；`output.flags` 交对象数组，每项含 `id`（必为入选的原 `candidate_id` 且至多出现一次）与非空 `defect`，无缺陷交 `[]`。已成功写文件只交 `path=selection_file`。严禁重编编号或标记落选项。
