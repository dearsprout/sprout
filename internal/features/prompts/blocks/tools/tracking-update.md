按 id 和读取时的 revision 修改事项。summary 用一句话说明当前进展。follow_up_at 可填带时区的 RFC 3339 时间，传 null 取消复查，省略保留原安排。复查不等于用户截止日。

不要传空串或字符串 "null"。单纯结案直接用 tracking.set_status。
