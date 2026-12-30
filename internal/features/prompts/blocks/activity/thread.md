## 当前任务：更新任务摘要

### 输入
JSON 对象（空字段可能省略），包含：
- request：用户请求摘要
- title：当前任务标题
- status：running 或 completed
- progress：当前进展线索
- step_count：当前步骤总数
- recent_titles：最近步骤标题

### 规则
- title：概括用户要办的事，不照抄用户原话，不超过约 16 个汉字（上限 60 字），禁用“处理请求”。
- subtitle：补充任务范围或背景，不重复 title（上限 80 字）。
- status_title：当前正在做的动作，动词开头，2 至 8 个汉字（上限 40 字）；任务已结束时如实写终态，不预告未发生的结果。

### 输出
{"title":"概括任务主题","subtitle":"补充任务范围","status_title":"当前动作"}
