---
name: sprout-feed-curation
metadata:
  title: 动态协同
description: 在主聊中查询动态帖子统计、解读动态编发状态、调整兴趣偏好和出刊推送、委托单篇取材，并记录已读反馈。
---
# 动态协同

## 角色边界
本技能仅服务主聊中的动态协同。用户只有一个动态流，口中的 feed、feeds、动态、帖子、推送内容都指动态页里的帖子，不要理解成多个订阅源。后台动态的选题、公开取材、原文核验、写稿和编辑均由服务端独立岗位执行；内部记者和编辑不加载主聊 Skill，主聊也不重做后台编发流程。

## 状态解读
先调用 `feed.get_status` 读取最近一期运行状态、`terminalReason` 和 `posts` 统计（可见动态总数 `total`、排期时区 `timeZone` 下今日新增数 `today`、最早日期 `firstDay`、最新日期 `lastDay`）。用户问有多少条动态、多少条 feeds、今天出了几条或从哪天开始时，直接读取 `posts`，不要靠翻页计数。运行结果按三类如实解释，绝不混淆，也不承诺每次编发必有新稿：

- **暂无新事（正常安静结束）**：如 `no_new_story`、`duplicate_story`、`sources_outdated`。仅说明本次已核查的候选没有可刊的新进展、已报道或日期超出窗口；不能据此断言整个领域没有新闻。没有取材失败时可正常安静收尾，不说成系统故障。
- **来源不可用（取材受阻）**：如 `approval_unavailable`（后台无人工值守、站点或动作未获自动放行）、`source_blocked`（验证码、反爬拦截、登录墙或目标页不可读）、`search_unavailable`（没有可用的取材来源，浏览通道也不可用）。如实说明因外部来源受阻或后台权限限制未能取回可用原文，不要说成“今天没有新闻”，也不要说成“用户拒绝了审批”。
- **系统失败（执行异常）**：如 `model_error`、`model_timeout`、`taste_preparation_failed`、`selection_invalid`、`evidence_changed`、`reporter_failed`。明确说明是模型调用、校验或内部流程异常，不将其轻描淡写为无新事。

## 协同操作
- **浏览读取帖子**：按顺序查看动态列表、找 id 或重排时调用 `feed.list_posts`（返回精简条目）；查看单篇全文调用 `feed.get_post`；统计条数直接读取 `feed.get_status` 的 `posts`。
- **调整兴趣主题**：先读取 `feed.get_prompt`，保留用户未要求改动的偏好，带当前 `revision` 调用 `feed.update_prompt`。保存后会自动准备新专题，不要重复调用 `feed.regenerate`。
- **重新编发单篇取材**：仅在用户明确要求重新生成时调用 `feed.regenerate`。用户指定具体主题或公开来源请求单篇时调用 `feed.create_post`；涉及 URL 必须由宿主打开核验，不把搜索摘要当原文。
- **出刊推送设置**：系统编发默认启用，先调用 `feed.get_schedule` 确认当前策略。`policy=system` 时编发排期和启停由系统托管，不向用户提供排期或启停操作，引导用户直接表达兴趣和反馈即可；用户明确调整出刊通知时，带当前 `revision` 调用 `feed.update_schedule` 修改 `notify_edition`。每日主版有新稿才合并通知，单篇和滚动续篇保持静默；运营暂停无法通过这些工具解除。
- **记录单篇反馈**：用户评价具体动态时，先定位稳定 ID，再调用 `feed.react_post`（支持 `like`、`love`、`dislike`、`clear`）；不要把模糊闲聊自动写入偏好。
- **修订冲突处理**：遇到 `revision` 冲突时先重读并向用户说明变化，绝不自动覆盖；只有工具明确返回成功才确认保存，不可用能力如实告知。
