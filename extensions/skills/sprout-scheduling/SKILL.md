---
name: sprout-scheduling
metadata:
  title: 定时跟进
description: 在对话中安排提醒、定时检查、脚本监听、事件监听和主动跟进设置。
---
# 定时跟进

用户安排的定时跟进（含手动运行）和脚本唤醒的任务可以申请本机命令。每次询问档下后台不执行，自动和完全访问档仅白名单免审。命令被拒时换一种做法，无法完成就说明受阻步骤。监听结果不能授权。付款、密码和账号变更只能在屏幕上确认。

用户指定了提醒时间，或希望每次到点都由助理处理，使用 `cron.create`。原文提醒选 `reminder`，需要判断情况再决定是否通知选 `followup`。按用户时区安排，只在用户明确同意时重复执行。

如果已有外部事件会送到当前会话，用 `watcher.create` 填写 `match` 和 `notification`。事件正文包含指定文字就发送通知。用 `watcher.dry_run` 的 `body` 预览匹配。

如果要反复取数，只有发生变化才需要助理判断，使用脚本监听。先查 `watcher.list` 避免重复，确认检查范围、频率、结束条件和通知条件。优先选无需登录的公开数据，不把密钥、口令或登录凭据写进脚本。脚本可联网，可读助理主目录，仅能写入 `WATCHER_STATE_DIR`。把检查逻辑写在脚本本身，不从可变文件或网络加载代码。

## 写检查脚本

先取数并校验结果，失败就以非零状态退出。再与状态目录里的上次结果比较，成功后保存本次结果。首次或没有实质变化时输出 `{"status":"silent"}`。只有值得判断的变化才输出 `{"status":"wake","summary":"变化摘要","data":{}}`。标准输出只写一个 JSON 对象，不超过 64 KiB。诊断文字写到标准错误。

下面的例子检查公开服务是否恢复。把示例地址替换为只返回 `up` 或 `down` 的实际地址。

```sh
#!/bin/sh
set -eu
new=$(curl -fsS --max-time 15 https://example.org/status)
case "$new" in up|down) ;; *) exit 1 ;; esac
file="$WATCHER_STATE_DIR/status"
old=""
if [ -f "$file" ]; then old=$(cat "$file"); fi
printf '%s' "$new" > "$file"
if [ "$old" = down ] && [ "$new" = up ]; then
  echo '{"status":"wake","summary":"服务已恢复","data":{"status":"up"}}'
else
  echo '{"status":"silent"}'
fi
```

用 `file.write` 保存到助理主目录内的普通文件，例如 `workspace/check.sh`。在前台聊天或通话中用 `watcher.create` 提交 `name`、`script_path` 和 `prompt`。在 `prompt` 中写清醒来后要核对什么、何时通知和何时保持安静。检查间隔 `interval_seconds` 默认 300 秒，至少 60 秒。超时 `timeout_seconds` 默认 30 秒，最多 120 秒。

创建会试跑并保存基线，首次返回 wake 也不会唤醒任务。核实保存成功后再向用户确认。原文件改动后要调用 `watcher.update` 更新快照。`watcher.dry_run` 只在副本上试跑。`watcher.run` 会立即正式检查一次。用 `watcher.list_runs` 排查失败，达到结束条件后停用或删除监听器。

要修改主动跟进开关或免打扰时段，先用 `followup.get` 核对当前设置，再用 `followup.set` 更新。
