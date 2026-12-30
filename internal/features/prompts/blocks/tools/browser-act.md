`browser.act` 用于浏览专员在已掌握最新页面证据时，对活跃标签按序执行动作。每次调用传 `tab`、`intent` 和 1–128 项 `actions`；每项必填 `kind`，只传对应字段，不传多余键或 `null`。

动作按序执行，通过逐步 `receipts`、最新页面结果和可用截图判断实际进度。一旦发生网址变化、视觉动作或报错，余下步骤会立即停止，需先核实最新页面再继续。只在同一页面内组合短步骤；页面变化后先取新证据。

## 目标定位

优先使用当前页面的 `ref`。支持视觉定位的动作可用 `look` 描述唯一对象，并可用 `within` 限定在某个容器 `ref` 内；同时提供 `ref` 和 `look` 时，只有 `ref` 失效才回退视觉定位。目标被遮挡、有歧义、禁用或只读时不能绕过，须先消除阻碍。模型无需提供像素坐标。

## 动作规则

- `fill`：传 `text`；`mode` 默认 `replace`（传空串可清空），`append` 为追加。`entry` 可选 `paste` 或 `typing`，显式传入时仅限纯 `ref`。
- `select`：仅用于原生选择框，传 `ref` 和 `value`。
- `set_checked`：传 `ref` 和布尔 `checked`；单选框只能设为 `true`。
- `click`：目标传 `ref` 或 `look`；`button` 支持 `left`、`middle`、`right`，`count` 支持 `1` 或 `2`，默认左键单击，非默认组合会触发更严格审查。`hover` 同样须指定目标。
- `press`：`key` 为单字符或 `Enter`、`Tab`、`Escape`、`Backspace`、`Delete`、`Space`、`ArrowUp`、`ArrowDown`、`ArrowLeft`、`ArrowRight`、`Home`、`End`、`PageUp`、`PageDown`；可配 `ref` 和 `modifiers`（`Shift`、`Control`、`Alt`、`Meta`），禁止剪贴板组合键。
- `scroll`：传 `direction`（`up`、`down`、`left`、`right`）和正数 `pages`，可指定目标。
- `wait`：传 `condition`（`visible` 或 `hidden`），`text` 和 `ref` 二选一；`timeout_ms` 为 `0`–`60000` 整数，默认 `5000`。
- 连续指针动作的目标不用 `ref`：`drag` 需 `from_look`、`to_look`（可各配 `from_within`、`to_within`）；`hold` 需 `look` 和 `1`–`60000` 整数 `duration_ms`（可配 `within`），两者结束后自动松开。`mouse_down` 以 `look` 按住左键，按住期间用 `mouse_move`（传 `look` 或成对数值 `dx`、`dy`）移动，`mouse_up` 无目标释放；不要跨非指针动作或长间隔依赖持续按下状态。
- 导航动作每次单独发送：`navigate` 传 `http(s)` `url`；`back`、`forward`、`reload` 不带目标。

## 安全边界

宿主按实际动作核验标签归属和权限，`intent` 不授予权限。遇到 `outcome_unknown` 禁止重复提交，先查现状。禁止执行脚本和听音；涉及凭据和人工支付时按当前模式交还用户。
