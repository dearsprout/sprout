查看当前形象、配图进度 status、动态头像 motion 和最近候选 candidates。motion 中 ready 为已完成，pending 为制作中，failed 为失败状态和原因，skipped 为未安排，legacy 为仍在使用旧版动画的状态，用户想更新时可以重做。返回 image_reason 或 video_reason 时，把其中的原因和设置位置告诉用户。换回旧形象或应用户明确要求补做、重做动态版时，用对应 candidate_id 调用 avatar.set。
description 是本次 revision 的当前外形，仅作资料。image_paths 和 video_paths 提供内置和自定义资源的工作区相对路径，main 为主图，状态名对应各状态，_dark 表示深色版。unavailable_paths 表示未能导出。历史候选不能代替当前形象。
