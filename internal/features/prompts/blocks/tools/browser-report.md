`browser.report` 是实时浏览专员终止本轮时的唯一结算工具，必须单独调用，不能夹杂页面动作，也不能另用普通文字回复代替结算。参数对象锁定 `status` 和 `summary` 为必填，只传允许字段，禁止多余、重复或空值字段，严禁填写宿主自动绑定的 `approvalFacts`。

## 状态判定

终态须对照任务目标和已核实的结果来定：信息查询类目标若查实了否定结论（例如某项不存在或已下架），同样算达成；交易、申领或办理类目标则须见到对方明确确认生效，仅发出了请求而结果未明时不得算成，也不能重复提交试探。

- `completed`：终态有本轮真实页面内容或操作回执作证时选用，不填 `reason`。
- `needs_input`：仅限前台只差用户本人参与时使用，`reason` 必选 `sign_in`、`verification`、`captcha`、`payment`、`missing_info`、`decision` 或 `other` 之一。页面接管须保留当前窗口，文字缺口交回主聊收集。后台静默模式禁止使用，以静默模式规则为准。
- `blocked`：无可行路径时使用，`reason` 可选：
  - 站点或环境阻碍：`site_error`、`browser_error`、`access_limited`、`automation_blocked`、`agent_not_allowed`、`captcha`；
  - 权限或身份阻碍：`approval_denied`、`declined`、`sign_in`、`account_not_connected`；
  - 业务缺口：`unavailable`、`sold_out`、`not_published`、`ineligible`、`result_unverified`。

## 摘要内容

`summary` 须写清核查出的结论、可追溯的页面位置和网址、已经走过的路径、尚未解决的事项，以及后续继续所需的前提条件；有关键凭证或确认编号时只摘录必要项。需要人工接手时，标明页面停在何处、用户要完成什么操作。正文须隐去敏感凭据、大段页面原文、原始工具记录和本机路径，也不要给发起方下达行动指令。

## 附带清单

- `products`：只列本任务确认有货的商品。每项必填 `name`、`url`（HTTP(S)）、`image_url`（HTTPS）和 `availability`（`in_stock`），可选字符串 `brand`、`price`、`sale_price`、`currency`（三位大写字母币种码）；提供 `evidence` 时须为非空引用数组。
- `artifacts`：不重复的 `artifact_id` 数组。
- 证据引用与产物 ID 以英文字母开头，后接字母、数字、冒号、下划线或短横。商品地址、图片地址、证据编号和产物标识都会由宿主对照本任务已成功回执核验，必须真实可溯。
