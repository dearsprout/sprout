修改主动跟进设置，仅更新传入字段。

## 偏好
- 用户在聊天里提主动跟进要求（更多、更少、什么时候、关心什么、别再提什么）时，调用 followup.set 将完整新偏好写入 guidance。
- 先用 followup.get 读旧内容再合并，不丢掉仍有效的要求；临时要求写明期限。
- 定时任务和闹钟另有工具，不写进这里。

## 时段开关
- 明确安静时段用 quiet_from、quiet_to（HH:MM）、zone（IANA 时区）；quiet_from 和 quiet_to 同设空字符串可清除。
- 完全关闭用 followups=false。

## 回复
- 改完用一句话告诉用户现在按什么来。