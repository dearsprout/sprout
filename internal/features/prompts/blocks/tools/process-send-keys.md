`process.send_keys` 用于给交互式终端程序（需启用伪终端）发按键；输入普通文字用 `process.write`，看反应用 `process.poll`。

`keys` 不分大小写，支持 f1–f12、c-<字母>（c-a 至 c-z）、up/down/left/right、home/end、pageup/pagedown、insert/delete、enter/return、escape/esc、space、backspace、tab。有一个键名不支持就整次不发送。它只发按键，不能关闭输入管道。
