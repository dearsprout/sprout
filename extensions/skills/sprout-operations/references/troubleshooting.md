# 常见故障排查

## 按现象查找

| 用户说的情况 | 查阅条目 |
| --- | --- |
| 服务打不开、启动不了、端口冲突 | [服务启动不了或端口被占用](#服务启动不了或端口被占用) |
| 配置校验失败、改完配置起不来 | [配置文件报错](#配置文件报错) |
| 手机或别的设备连不上 Sprout | [手机或其他设备连不上](#手机或其他设备连不上) |
| 软件更新失败、提示无法安装 | [软件更新失败](#软件更新失败) |
| 没反应、提示没配模型、密钥错误、限流、额度用完 | [模型调用](#模型调用) |
| Codex、Qoder、Antigravity 用不了或未登录 | [外部运行时未登录或未安装](#外部运行时未登录或未安装) |
| 浏览器打不开、启用失败、提示沙箱或缺少依赖库 | [云端浏览器](#云端浏览器) |
| 网页点麦克风提示要 HTTPS | [网页麦克风不可用](#网页麦克风不可用) |
| 语音通话打不通、听写转不了文字 | [语音功能](#语音功能) |
| iPhone 或网页收不到通知 | [系统通知](#系统通知) |
| 联网搜索没有结果或来源不可用 | [搜索没有结果或来源不可用](#搜索没有结果或来源不可用) |
| 应用搭建失败、应用内容不刷新 | [应用运行](#应用运行) |
| 连接器登录过期、助理邮箱收发不了 | [连接器](#连接器)、[助理邮箱](#助理邮箱) |
| 定时任务没执行、动态长时间不更新 | [定时调度](#定时调度) |
| 查不到日志、日志文件不存在或一直没新记录 | [日志本身读不到](#日志本身读不到) |

---

## 服务运行

### 服务启动不了或端口被占用

- **现象**：访问服务无响应，`sprout start` 启动失败，或 `sprout status` 返回 `Sprout is stopped`。
- **怎么查**：请用户在运行 Sprout 的电脑终端执行 `sprout status`、`sprout doctor` 和 `sprout logs -n 100`。
  - 提示「此实例已托管，请使用 sprout start 启动。」表示已开启自动启动，不能直接执行 `sprout run`。
  - 提示 `sprout is already running` 表示实例已在运行。
  - 日志中出现地址或端口占用报错，表示当前 `settings.listen` 端口已被其他程序占用。
- **怎么修**：
  - 端口被占用：停掉占用端口的程序，或在 `config.yaml` 修改 `settings.listen` 为空闲端口，执行 `sprout doctor` 后运行 `sprout restart`。
  - 已托管实例：改用 `sprout start` 启动，用 `sprout status` 确认状态。
  - 若 `sprout doctor` 报配置或目录错误，转看[配置文件报错](#配置文件报错)。

### 配置文件报错

- **现象**：服务启动失败，或 `sprout doctor`、`sprout config` 报错退出。
- **怎么查**：请用户在主机终端执行 `sprout doctor`，核对具体报错（常见为 `config.yaml` 权限不是 `0600`、`SPROUT_HOME` 权限不是 `0700`、YAML 语法错误或未知字段、缺少必填文本岗位）。
- **怎么修**：读取 `skill.read({"id":"sprout-operations","path":"references/config.md"})` 对照「常见配置报错」修正，执行 `chmod 600` 收紧配置文件权限，确认 `sprout doctor` 通过后再执行 `sprout restart`。

### 手机或其他设备连不上

- **现象**：运行 Sprout 的本机可以打开，但同一局域网下的手机、平板或其他电脑无法打开，客户端显示「未连接」或「已断开连接」。
- **怎么查**：用 `sprout.get_config`（`section="settings"`）查看 `settings.listen`，或在主机终端执行 `sprout status` 查看当前监听地址。默认值为 `127.0.0.1:8780`，只接受本机连接。
- **怎么修**：
  - 局域网访问：由用户在 `config.yaml` 将 `settings.listen` 改为该电脑的局域网私网 IP 加端口（例如 `192.168.1.10:8780`）。`settings.listen` 只接受回环或私网 IP，不接受 `0.0.0.0` 或公网 IP。修改后执行 `sprout doctor` 和 `sprout restart`，再确认两台设备在同一局域网且系统防火墙放行对应端口。
  - 公网或域名访问：不要把 HTTP 端口直接暴露到公网，按 `skill.read({"id":"sprout-onboarding","path":"references/https.md"})` 通过反向代理配置 `external_access`。

### 软件更新失败

- **现象**：在 `设置 › 服务配置 › 软件更新`、主聊升级或执行 `sprout update` 时失败。
- **怎么查**：查看界面提示、`sprout.check_update` / `sprout.apply_update` 返回错误，并用 `sprout.read_logs` 查 `daemon` 日志。常见原因：
  - 仍有任务、语音通话或浏览器窗口在运行（等待 1 分钟后取消升级）。
  - 磁盘空间不足。
  - 无法下载发布文件、发布地址无效，或安装包校验失败。
  - 当前是开发版本，或尝试降级程序、数据库、配置。
  - 数据库迁移或新版本启动检查未通过（会自动回滚到原版本）。
- **怎么修**：先结束进行中的任务、通话和浏览器窗口再重试；清理磁盘空间；检查主机网络和发布地址；升级前可先用 `sprout.check_update` 或终端 `sprout update --check` 确认可连接发布源。自动回滚后可查看 `daemon` 日志确认具体失败原因再重试。

---

## 模型调用

### 模型没有配置

- **现象**：聊天无法回复，或后台任务、图片、听写、通话提示缺少模型。
- **怎么查**：调用 `setup.get_status` 查看 `roles` 中各岗位的 `available`、`provider`、`runtime` 和 `accounts`、`runtimes`；服务无法对话时在终端运行 `sprout doctor`。
- **怎么修**：
  - 已有可用账号或本机智能体：用 `setup.set_model` 为对应岗位选择模型。
  - 还没有可用来源：调用 `setup.request_model` 出示模型配置卡片，或请用户在 `设置 › 服务配置 › 运行时` 添加模型提供商，再到 `设置 › 服务配置 › 模型配置` 选择岗位。详细流程见 `sprout-onboarding`。

### 密钥无效

- **现象**：模型调用失败，日志或提示出现 401/403、`invalid api key`、`authentication`、`permission denied`，或 `sprout doctor --probe-model` 失败。
- **怎么查**：用 `sprout.read_logs` 查 `daemon` 日志中的状态码和错误摘要；无法对话时请用户在终端运行 `sprout doctor --probe-model`。不在聊天中索要或查看密钥。
- **怎么修**：请用户在 `设置 › 服务配置 › 运行时` 更新对应模型提供商的密钥，或手工修改 `config.yaml` 的 `model_providers.<id>.api_key`（只填原始密钥，不写 `Bearer ` 前缀）。手工改文件后执行 `sprout doctor --probe-model` 和 `sprout restart`。

### 额度用完或限流

- **现象**：聊天报错额度不足或限流（429、`insufficient_quota`、`insufficient balance`、`rate limit`、`throttling`）；后台任务、动态、灵感或应用刷新暂停。
- **怎么查**：用 `sprout.read_logs` 查 `daemon` 日志确认错误类型；请用户在 `设置 › 服务配置 › 运行时` 查看对应账号或本机智能体是否处于暂停状态及预计恢复时间。额度耗尽后，同一账号下的后台任务会自动暂停并退避重试。
- **怎么修**：等待额度恢复或限流解除；也可请用户在提供商后台充值或更换密钥（更换密钥后暂停立即解除），或在 `设置 › 服务配置 › 模型配置`（或通过 `setup.set_model`）将岗位切换到其他可用模型提供商或本机智能体。

### 模型不可用

- **现象**：请求返回 `model not found`、`not supported`，或日志出现 `runtime roles need attention`、思考强度不支持。
- **怎么查**：调用 `setup.get_status`（传入对应 `role`）核对岗位选定的模型是否仍在候选中；用 `sprout.read_logs` 查 `daemon` 日志。手工改配置时对照 `skill.read({"id":"sprout-operations","path":"references/config.md"})` 和 `skill.read({"id":"sprout-operations","path":"references/remote-models.md"})`（例如 `responses` 协议不可设置 `thinking`）。
- **怎么修**：通过 `setup.set_model` 或在 `设置 › 服务配置 › 模型配置` 改选候选列表中的有效模型；若因思考强度报错，调整或去掉该岗位的 `thinking` 配置。

### 外部运行时未登录或未安装

- **现象**：选用 Codex、Qoder 或 Antigravity 时无法对话或检测失败，状态显示 `not_installed`、`not_logged_in`、`probe_timeout` 或 `probe_failed`。
- **怎么查**：调用 `setup.get_status` 查看 `runtimes` 中的 `installed`、`logged_in` 和 `state`，或请用户查看 `设置 › 服务配置 › 运行时`。
- **怎么修**：请用户在运行 Sprout 的电脑终端安装对应程序并登录：
  - Codex：`codex login`
  - Qoder：`qodercli login`
  - Antigravity：`agy`（按提示登录）
  完成后在 `设置 › 服务配置 › 运行时` 重新检测，再调用 `setup.get_status` 复查。本机智能体不提供听写、实时通话和语音播报，这些岗位需单独配置模型提供商或本机听写。

---

## 云端浏览器

### 浏览器未启用或已停用

- **现象**：浏览器工具提示「还没启用浏览器」或「浏览器已停用」，`setup.get_status` 中 `browser` 项状态为 `missing`、`detected` 或 `disabled`。
- **怎么查**：调用 `setup.get_status` 查看 `items` 中 `item="browser"` 的 `state`、`supported`、`reason`；调用 `sprout.get_config`（`section="settings"`）核对 `settings.browser` 是否为 `disabled`。
- **怎么修**：
  - 若 `settings.browser` 为 `disabled`，先用 `sprout.set_config` 申请改为 `auto`（需用户在界面确认）。
  - 未启用时调用 `setup.install(item="browser")` 启用。若需要下载安装包，先向用户说明大小和用途再执行。
  - 若启用或启动失败，**以工具返回的原因和命令为准**，不自拟命令。

### Ubuntu 24.04 起沙箱受限

- **现象**：在 Ubuntu 24.04 及以后版本上启用或启动浏览器失败，提示系统的 AppArmor 限制了非特权用户命名空间，浏览器无法启动沙箱。
- **怎么查**：查看 `setup.get_status` 中 `browser` 项的 `reason`，或直接查看 `setup.install(item="browser")`、浏览器工具返回的失败原因和修复命令。
- **怎么修**：**以工具返回的原因和命令为准，不要自拟命令，也不要关闭浏览器沙箱。**
  - 首选：由用户在主机安装官方 Google Chrome 安装包，保持 `settings.browser` 为自动检测（`auto`），再重新调用 `setup.install(item="browser")` 启用。
  - 备选：确认目标程序路径可信后，由用户本人在本机终端用管理员权限执行工具返回的 AppArmor 放行命令，完成后重新调用 `setup.install(item="browser")` 并复查 `setup.get_status`。

### 缺少系统依赖库

- **现象**：启用或启动浏览器失败，提示「缺少系统依赖库」并列出缺失的库名。
- **怎么查**：查看 `setup.get_status` 中 `browser` 项的 `reason`，或查看 `setup.install(item="browser")`、浏览器工具返回的失败提示，以工具返回的缺库名称为准。
- **怎么修**：请用户用系统包管理器安装缺失的依赖库，装好后重新调用 `setup.install(item="browser")` 验证。

### ARM Linux 不支持内置安装包

- **现象**：在 ARM Linux 主机上，`setup.get_status` 中 `browser` 项状态为 `unsupported`，提示「此平台没有内置浏览器安装包」。
- **怎么查**：调用 `setup.get_status` 核对 `browser` 项的 `supported` 和 `reason`（内置安装包仅支持 macOS arm64 和 Linux amd64）。
- **怎么修**：由用户在本机安装系统支持的 Chrome 或 Chromium，确保可执行文件在 `PATH` 中，或在 `config.yaml` 的 `settings.browser` 填写该程序的绝对路径，重启服务后复查 `setup.get_status`。

---

## 网页麦克风

### 网页麦克风不可用

- **现象**：网页端点击通话或语音输入弹出「使用麦克风需要 HTTPS」，或浏览器拒绝录音。
- **怎么查**：调用 `setup.get_status` 查看 `https` 字段（是否开启、`url`、`certificateUrl`、`fingerprint`），并确认用户当前使用的是 `https://` 地址。iPhone 和 Mac 应用不受网页 HTTPS 限制。
- **怎么修**：开启内置 HTTPS、在设备上安装并信任证书、配置反向代理或排查证书警告，统一按 `skill.read({"id":"sprout-onboarding","path":"references/https.md"})` 执行，不在此重复。若已使用受信任的 HTTPS 仍无法录音，请用户检查浏览器网站设置中的麦克风权限和本机麦克风设备。

---

## 语音功能

### 语音通话用不了

- **现象**：点通话无法接通、提示通话模型不可用，或提示没有麦克风权限、没有音频输入。
- **怎么查**：调用 `setup.get_status` 检查 `call` 岗位是否 `available`；用 `sprout.read_logs` 查通话日志，例如 `{"source":"daemon","recent":"2h","keyword":"voice audio stats"}`。确认用户所用客户端（网页、iPhone、Mac）。
- **怎么修**：
  - 缺少通话模型：本机智能体不支持实时通话，调用 `setup.request_model(role="call")` 出示配置卡片，或请用户在 `设置 › 服务配置 › 运行时` 添加支持实时通话的模型提供商，再到 `设置 › 服务配置 › 模型配置` 选中通话模型。
  - 麦克风权限问题：网页端须先满足 HTTPS（见 `skill.read({"id":"sprout-onboarding","path":"references/https.md"})`）并在浏览器网站设置允许麦克风；iPhone 请用户在系统「设置 › Sprout」打开麦克风权限；确认麦克风设备可用且未被占用。

### 听写用不了

- **现象**：点击语音输入弹出模型配置、提示语音输入不可用、没有识别出文字或提示没有听到声音。
- **怎么查**：调用 `setup.get_status` 查看 `speech` 岗位的 `available` 和 `items` 中 `local_qwen_asr` 的状态及失败原因；用 `sprout.read_logs` 查 `daemon` 日志。
- **怎么修**：
  - 缺少听写模型：Apple 芯片 Mac 可用 `setup.set_model` 为 `speech` 岗位选用免密钥的 `local_qwen_asr`（首次约 1 GB，下载失败时可用 `setup.install(item="local_qwen_asr")` 重试）；其他平台或使用在线听写时，调用 `setup.request_model(role="speech")` 或在 `设置 › 服务配置 › 运行时` 添加听写模型提供商并在 `模型配置` 启用。
  - 麦克风权限或录音超时：按设备检查麦克风权限和 HTTPS（见上条）；网页听写单次最长 30 秒，超出需分段录入。

---

## 系统通知

### iPhone 收不到通知

- **现象**：iPhone 切到后台后，收不到助理回复、定时提醒或每日动态出刊通知。
- **怎么查**：
  - 请用户查看 iPhone 端 `设置 › 通知` 的状态提示：是否显示「系统设置中已关闭 Sprout 的通知」或「当前服务未配置 Apple 通知」。
  - 用 `sprout.get_config`（`section="settings"`）检查 APNs 相关项是否已配置；用 `sprout.read_logs` 查 `daemon` 日志是否有 `iOS push is unavailable` 或 `notification queue failed`。
  - 若只是收不到每日动态通知，再查 `feed.get_schedule` 的 `notifyEdition` 和 `followup.get` 的安静时段。
- **怎么修**：
  - 权限或开关关闭：请用户在 iPhone 系统「设置 › 通知 › Sprout」开启允许通知，并在 Sprout 的 `设置 › 通知` 打开「允许通知」。
  - 服务端未配置 APNs：需要带推送权限的 iOS 签名包，并在 `config.yaml` 配置 `apns_team_id`、`apns_key_id`、`apns_key_file`、`apns_topic`、`apns_environment`（对应 `SPROUT_APNS_*`），配置后重启服务。
  - 每日动态出刊通知受安静时段限制，按需打开「每日动态出刊通知」或调整安静时段。

### 网页收不到通知

- **现象**：浏览器端 `设置 › 通知` 开关不可用，或开启后收不到通知。
- **怎么查**：请用户查看网页 `设置 › 通知` 下的提示（非 HTTPS 会提示「网页通知需要通过 HTTPS 访问 Sprout」；服务端未配密钥会提示「当前服务尚未配置网页通知」；浏览器拒绝会提示网站权限被阻止；iPhone 和 iPad 浏览器会提示先添加到主屏幕）；同时用 `sprout.read_logs` 查 `daemon` 日志是否有 `Web Push is unavailable`。
- **怎么修**：
  - 非 HTTPS：先按 `skill.read({"id":"sprout-onboarding","path":"references/https.md"})` 开启 HTTPS 并在设备上信任证书。
  - 浏览器拦截或未添加到主屏幕：在浏览器网站设置中允许 Sprout 通知；iPhone 和 iPad 网页需先添加到主屏幕再开启「允许通知」。
  - 服务端未配置 Web Push：请用户在 `config.yaml` 的 `settings` 配置 `web_push_vapid_private_key` 和 `web_push_vapid_subject`（`https://` 或 `mailto:` 地址，对应 `SPROUT_WEB_PUSH_VAPID_*`），然后重启服务。

### 应用在前台时收不到推送

- **现象**：iPhone 一直停留在 Sprout 界面时，助理回复没有弹出系统推送横幅。
- **怎么查**：确认当时 Sprout 是否处于 iPhone 前台。
- **怎么修**：这是正常行为。iPhone 在前台活跃期间，服务端会抑制外部 APNs 推送，回复直接显示在界面内，切到后台后不会补发前台期间的推送；切到后台后新产生的回复和提醒会正常推送。网页端通知直接发往浏览器订阅，不受前台抑制影响。

---

## 公开搜索

### 搜索没有结果或来源不可用

- **现象**：联网搜索返回空结果、报错 `no available public search source`，或特定搜索源长期没有返回。
- **怎么查**：
  - 用 `sprout.get_config`（`section="search"`）查看各来源的 `enabled`、权重和密钥配置状态；用 `sprout.get_config`（`section="settings"`）查看 `network_mode`、`network_dns` 和代理配置。
  - 用 `sprout.read_logs` 查 `daemon` 日志，核对失败类型（如限流 `rate_limited`、超时 `timeout`、DNS/TLS/代理错误、月度额度耗尽或连续失败触发熔断冷却）。
- **怎么修**：
  - 内置免密钥源（GDELT、RSS/Atom、Hacker News、GitHub、arXiv、维基百科）被关闭时，可用 `sprout.set_config` 申请重新启用（需界面确认）。
  - 可选密钥源（Tavily、SearXNG、Baidu、Perplexity）缺少或密钥失效时，请用户在 `config.yaml` 的 `secrets` 填写对应密钥并重启；Tavily 额度耗尽时会自动退回免费来源。
  - 网络或代理报错时，核对 `settings.network_mode`（`direct` 或 `proxy`）、`network_dns`、`network_proxy`，改后执行 `sprout doctor` 和 `sprout restart`。
  - 外部运行时自带搜索报错时，同时检查对应本机智能体的登录状态和额度。

---

## 应用运行

### 应用搭建失败

- **现象**：新建或修改应用失败，提示「应用搭建中断，未发布本次修改」、「应用检查连续三次未通过」或「页面已做好，审查没有完成」。
- **怎么查**：调用 `subagent.list` 传入搭建任务 `id` 查看失败阶段和 `error`；用 `sprout.read_logs` 按 `work_id` 查 `daemon` 日志；同时调用 `setup.get_status` 检查 `background` 模型和云端浏览器状态（应用验证需要渲染截图）。
- **怎么修**：
  - 云端浏览器未启用或启动失败：先按[云端浏览器](#云端浏览器)修复，再重试搭建。
  - `background` 模型报错、超时或额度耗尽：先按[模型调用](#模型调用)恢复模型，再用 `subagent.send` 续做原搭建任务。
  - 连续审查未通过或页面校验失败：对照 `error` 说明具体问题，调整或拆分需求后用 `subagent.send` 补充要求继续修改。

### 应用刷新失败

- **现象**：动态应用的定时刷新或数据更新失败，页面数据未变化。
- **怎么查**：调用 `app.inspect` 核对应用当前版本和动作；用 `sprout.read_logs` 查 `daemon` 日志中的 `app capability` 记录或失败码（常见：`publication_changed` 应用已发新版、`app_unavailable` 应用不可用或已归档、`app_task_forbidden` / `public_search_denied` 权限未放行、`quota` / `limited` 额度不足或限流、`timeout` 超时）；同时用 `setup.get_status` 检查 `background` 和 `image` 模型。
- **怎么修**：
  - 应用已换版（`publication_changed`）：旧版定时刷新已失效，按最新版本重新设置 `app.schedule_refresh`。
  - 权限被拒绝：请用户在 `设置 › 权限` 核对并允许该应用所需的搜索或能力权限。
  - 模型或生图额度耗尽：恢复对应账号额度或切换模型后，暂停的刷新任务会自动继续。
  - 联网搜索或抓取失败：先按[搜索没有结果或来源不可用](#搜索没有结果或来源不可用)排查网络和来源。

---

## 连接器

### 连接器登录失效或需要重新连接

- **现象**：调用连接器失败，提示「需重新连接」「需要重新授权」「未连接」或「这次登录已过期」。
- **怎么查**：调用 `connector.search` 查看目标连接器的 `status`；若为命令行连接器（如 GitHub），同时调用 `setup.get_status` 检查对应命令行程序是否已安装。
- **怎么修**：
  - 内置连接器：在聊天中调用 `connector.connect(connector_id=...)` 出示连接卡片，用一句中文说明连上后能做什么，请用户点击卡片重新登录或授权（30 分钟内完成会自动继续原请求）；不要改用浏览器试探同一服务。用户也可在 `设置 › 连接器` 找到对应服务点「重新连接」。
  - 命令行连接器：未安装程序时先用 `setup.install` 安装；登录失效请用户在 `设置 › 连接器` 按引导重新登录。

---

## 助理邮箱

### 助理邮箱无法收发或认证失败

- **现象**：助理邮箱显示「邮箱拒绝登录，请更新授权码后再试」「连接中断，正在重试」「已暂停收信」，或回信失败、发信结果不明。
- **怎么查**：加载 `mailbox` 工具组并调用 `mailbox.read` 查看 `state`、`description` 和 `lastSyncedAt`；用 `sprout.read_logs` 查 `daemon` 日志。注意：助理自己的邮箱在助理面板的「邮箱」里管理；用户个人邮箱连接器在 `设置 › 连接器` 里管理。
- **怎么修**：
  - 授权码失效：请用户打开助理面板的「邮箱 › 邮箱设置」更新服务商提供的授权码（不要在聊天中发送授权码）；若使用 AgentMail 且拒绝登录，检查该邮箱是否仍可用。
  - 已暂停或待验证：请用户在助理面板的「邮箱」恢复收信，或填写发到本人邮箱的 6 位验证码（24 小时内有效，过期可重新获取）。
  - 发信待确认或结果不明：助理发信默认逐封确认，请到对应邮件往来中确认；若提示发信结果不明，请用户到邮箱「已发送」核对，系统不会自动重发。
  - 网络中断：系统会自动重试，持续异常时检查主机网络以及自定义邮箱的 IMAP/SMTP 主机、端口和加密方式（TLS 或 STARTTLS）。

---

## 定时调度

### 定时任务没有执行

- **现象**：到设定时间没有收到定时提醒或定时跟进结果。
- **怎么查**：
  - 调用 `cron.list` 或 `cron.get(id=...)` 核对 `state`（如 `scheduled`、`paused`、`cancelled`）、`due`、`cron` 和 `timeZone`。
  - 调用 `followup.get` 检查安静时段（`quietFrom`、`quietTo`）和时区。普通定时提醒不受主动跟进总开关关闭影响，但处于安静时段时会延后送达。
  - 调用 `setup.get_status` 确认 `background` 模型可用且未因额度暂停；用 `sprout.read_logs` 查 `daemon` 日志确认到期时服务正常运行。
- **怎么修**：
  - 已暂停：调用 `cron.resume(id=...)` 恢复；需要立即验证可调用 `cron.run(id=...)`。
  - 时间或时区不对：调用 `cron.update` 修改带时区的时间或五字段 cron 表达式和 IANA 时区。
  - 安静时段延迟、服务未运行或模型不可用：调整安静时段（`followup.set`）、确认服务运行（`sprout status`）或恢复 `background` 模型。一次性提醒若超过有效截止时间（默认 24 小时）会过期，需要重新创建。

### 动态没有更新

- **现象**：动态页长时间没有新内容，或过了每日出刊时间没有出新的一期。
- **怎么查**：
  - 调用 `feed.get_status` 和 `feed.get_schedule` 查看 `generationPaused`、`schedule.enabled`、出刊时间、时区、`lastScheduleSlot`（含最近槽位状态和原因，如 `operator_paused`、`model_unavailable`、`quiet_hours`、`quiet_alternate_day`、`cooldown`、`activity_tier_hold`）及 `latestRun`。
  - 调用 `sprout.get_config`（`section="feed_system"`）查看 `policy`、`anchor` 和运营控制开关（`controls.disabled`、`editionsPaused`、`shortsPaused`、`holdout`）。
  - 调用 `setup.get_status` 检查 `background` 模型和账号暂停状态；用 `sprout.read_logs` 查 `daemon` 日志和搜索源异常。
- **怎么修**：
  - 调度关闭或时间、时区不符：用 `feed.update_schedule` 打开开关或调整时间和时区，或用 `sprout.set_config` 修改 `settings.feed_system.anchor` 和 `policy`。默认跟随客户端上报的用户时区，未上报时按 UTC 计算。
  - 运营暂停开关开启（`controls.*`）：须由用户手工编辑 `config.yaml` 关闭对应开关并重启服务。
  - 模型不可用或额度暂停：恢复 `background` 模型或切换模型提供商。
  - 命中安静时段、冷却期或低活跃隔日出刊属于正常节奏；如需立刻生成一期，可调用 `feed.regenerate`。

---

## 日志读取

### 日志本身读不到

- **现象**：调用 `sprout.read_logs` 返回「没有找到运行日志文件。」或「该日志不可用或路径受保护。」，或查到的日志一直停在旧时间没有新记录。
- **怎么查**：
  - 确认服务启动方式：直接在终端前台运行 `sprout run`，或由用户自己写的系统服务启动时，日志输出到终端或系统日志，不会写入 `${SPROUT_HOME}/daemon.log`。
  - 查安全审计日志（`source="audit"`）返回空记录时，用 `sprout.get_config`（`section="security"`）确认 `security.audit.enabled` 已开启，并确认所选时间段内确实发生过审查事件。
- **怎么修**：
  - 前台手动运行的实例：改用 `sprout start` 启动后台服务，或直接在运行 `sprout run` 的终端查看输出。自己写的系统服务可改用 `sprout autostart enable`，或把服务输出追加到 `daemon.log`。
  - 权限或文件类型异常：确认 `${SPROUT_HOME}` 权限为 `0700`，`daemon.log` 为当前用户拥有的普通文件（权限 `0600`，非符号链接或硬链接），修正后重新调用 `sprout.read_logs` 复查。
