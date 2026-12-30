# Sprout 配置参考

## 文件位置

- 配置文件默认位于 `${SPROUT_HOME}/config.yaml`。
- `SPROUT_HOME` 默认路径：
  - macOS：`$HOME/Library/Application Support/sprout`
  - Linux：`$XDG_DATA_HOME/sprout`（未设置 `$XDG_DATA_HOME` 时为 `$HOME/.local/share/sprout`）
- 可通过 CLI 参数 `--home <绝对路径>` 或环境变量 `SPROUT_HOME` 更换状态目录，通过 `--config <路径>` 或 `SPROUT_CONFIG` 指定配置文件。
- 配置顶层必须有整数 `version: 1`。运行 `sprout config` 只校验，不创建文件。
- 迁移时保留数据目录中的 `instance-id` 和对应的助理主目录。`settings.cache_dir` 或 `SPROUT_CACHE_DIR` 指定缓存根目录，程序自动追加实例编号。
- 文件系统约束：
  - `config.yaml` 必须是普通文件，组和其他用户不能有任何权限（建议 `chmod 600`），大小不超过 1 MiB。
  - `${SPROUT_HOME}` 必须是当前用户拥有的私有目录（`chmod 700`）。
  - 拒绝符号链接、未知字段、重复键、`null`、YAML 别名、合并键（`<<`）和多文档（`---`）。
  - 默认位置的 `config.yaml` 不存在时按环境变量和内置默认值启动；显式指定 `--config` 或 `SPROUT_CONFIG` 时文件必须存在。

## 配置优先级

从高到低依次生效：

1. CLI 参数 `--set KEY=value`
2. 环境变量（`settings` 的显式空值覆盖文件值，下列四个顶层对象的空字符串不覆盖文件值）
3. `config.yaml`
4. 内置默认值

顶层对象环境变量映射：

- `roles` 对应 `SPROUT_ROLES`（按字段覆盖）
- `model_providers` 对应 `SPROUT_MODEL_PROVIDERS`（同名 provider 条目整项替换，防止新地址继承旧密钥）
- `security` 对应 `SPROUT_SECURITY`（按字段覆盖）
- `secrets` 对应 `SPROUT_SECRETS`
- `settings` 下的小写 `snake_case` 键对应 `SPROUT_<大写键名>`（例如 `listen` 对应 `SPROUT_LISTEN`，YAML 中不写 `sprout_` 前缀）

## 顶层分段

以下示例中的地址、密钥和模型名按实际提供商替换。

```yaml
version: 1
settings:
  listen: "127.0.0.1:8780"           # 回环或私网 IP:端口，也接受 localhost:端口
  # cache_dir: "/path/to/sprout-cache"
  # workspace_dir: "/path/to/.sprout"         # 默认 $HOME/.sprout，独立于 SPROUT_HOME
  # database_path: "/path/to/sprout/sprout.db"
  # skills_dir: ""                   # 额外受管技能目录
  # browser: "auto"                  # 空（停用）| auto | Chrome/Chromium 绝对路径
  # network_mode: "direct"           # direct | proxy
  # network_dns: "system"            # direct 模式有效：system | cloudflare | DNS IP（可带端口）
  # network_proxy: "http://127.0.0.1:7890" # 仅 proxy 模式填写，须带端口：http:// | https:// | socks5h://

cli:
  json: false
  timeout: "30s"                     # 示例值，省略时各命令使用各自的时限
  no-start: false

commands:
  logs:
    lines: 100

secrets: {}                          # 如 {tavily: REPLACE_WITH_TAVILY_API_KEY}

model_providers:
  text_primary:
    protocol: chat_completions
    base_url: https://api.example.com/v1
    api_key: REPLACE_WITH_TEXT_API_KEY
  local_decision:
    protocol: systemone
    base_url: http://127.0.0.1:8765
    model: jev-style-0.8b-decision-v3

roles:
  main:
    provider: text_primary
    model: model-fast
    thinking: disabled               # default | enabled | disabled，responses 协议省略
    timeout: 120s                    # 1s–5m
  background:
    provider: text_primary
    model: model-reasoning
    thinking: enabled
    timeout: 180s
  summary:
    provider: text_primary
    model: model-fast
    thinking: disabled
    timeout: 30s
  # browser:                         # 可选，省略时依次继承 background、main
  #   provider: text_primary
  #   model: model-vision
  #   thinking: disabled
  #   timeout: 90s
  #   image_input: true              # 仅 browser 岗位可设此字段
  # speech: {provider: asr_provider, model: asr-model}
  # call: {provider: voice_provider, model: realtime-model}
  # synthesis: {provider: tts_provider, model: tts-model}
  # image: {provider: image_provider, model: image-model}
  # video: {provider: video_provider, model: video-model}

security:
  storage:
    logs_dir: logs/security          # 相对 SPROUT_HOME，禁止绝对路径、..、符号链接
  approval:
    website_defaults:
      enabled: true                  # false 停用内置网站预置；用户人工规则仍生效
      preset: standard               # 当前唯一有效值：standard
    model:
      enabled: false                 # 写了 provider 时该条目须已在 model_providers 定义；未启用可省略 provider
      provider: local_decision
      queue_timeout: 2s
      inference_timeout: 5s
      scores:                        # 仅判别模型（systemone）使用
        allow_threshold: 0.8
        min_margin: 0.5
    on_model_error: human            # human | block
    on_uncertain: human              # human | block
    sensitive_actions: human         # human | block
  network_egress:
    enabled: false
    provider: local_decision
    queue_timeout: 2s
    inference_timeout: 5s
    on_error: human_review           # human_review | block
    on_finding: human_review         # human_review | block
  content_safety:
    enabled: false
    provider: text_primary           # 也可引用 systemone，此时省略 model 和 thinking
    model: model-fast                # 明确指定，禁止 auto
    thinking: disabled
    targets:
      model_input: true
      model_reasoning: false
      model_output: true
      tool_input: false
    queue_timeout: 3s
    inference_timeout: 20s
    on_error: hold                   # hold | block
    on_finding: block                # 仅 block
  prompt_injection:
    enabled: false
    provider: text_primary
    model: model-fast
    thinking: disabled
    sources:
      web_content: true
      tool_output: false
      quoted_content: false
    queue_timeout: 2s
    inference_timeout: 5s
    on_error: quarantine             # quarantine | block
    on_finding: quarantine           # quarantine | block
  audit:
    enabled: true
    level: info                      # error | warn | info | debug
    retention_days: 14               # 1–3650
```

## 在聊天中查看和修改设置

- 用 `sprout.get_config` 分组查看脱敏后的普通设置，用 `sprout.set_config` 申请逐项修改，等用户在界面确认。
- 只读项（如监听地址、密钥、安全策略、运营暂停开关）按工具提示由用户在设置页或配置文件手工处理。

## 文本岗位规则

- 岗位支持两类来源：外部运行时（Codex、Qoder、Antigravity）填写 `runtime`，内置连接填写 `provider`。
- 内置文本岗位用途：`main`（主聊、旁聊、结果汇总）、`background`（子任务、定时任务、应用搭建、动态采写）、`summary`（摘要、标题、偏好整理）；使用内置文字模型时，这三项都必须显式指定有效 `provider` 和 `model`。
- `roles.browser` 可省略；省略时按 `background`、`main` 顺序继承完整配置（包含 `thinking` 和 `timeout`）。
- 预置厂商的模型能力由服务端内置，连接禁止填写 `models`。自定义及本机连接可在 `models[].inputs` 声明 `image`。未声明时，`roles.browser.image_input: true` 只对浏览岗位开放截图和视觉定位。
- 路径类设置项（`cache_dir`、`workspace_dir`、`database_path`、`browser` 为可执行文件时）在 YAML 中必须填展开后的真实绝对路径，不接受相对路径、字面量 `~/` 或未展开的 `$HOME`。

## 校验生效

修改 `config.yaml` 后按以下顺序操作（若 `sprout` 不在 `PATH` 中，使用该程序的绝对路径）：

```sh
# 1. 收紧配置文件权限（以 macOS 默认路径为例）
chmod 600 "$HOME/Library/Application Support/sprout/config.yaml"

# 2. 只读校验配置、目录、数据库、提示词和模型配置
sprout doctor

# 3. 可选：向主聊模型发送最小探针，确认连通性和密钥
sprout doctor --probe-model

# 4. 重启守护进程加载新配置
sprout restart

# 5. 检查运行状态和监听地址
sprout status
```

补充说明：

- 指定非默认实例目录时，给上述命令加上 `--home "<绝对路径>"` 或 `--config "<文件路径>"`。
- `sprout paths` 可打印当前生效的 `deploy`、`workspace`、`state`、`database`、`promptsOverrides` 路径。
- 在 Web 或 iOS 设置页修改 `roles` 岗位时，服务端校验通过后原子写回 `config.yaml` 并对新请求生效；若进程启动时 `SPROUT_ROLES` 覆盖值非空，设置页呈只读状态。直接手工编辑文件后必须执行 `sprout restart`。

## 日志排查

- **对话中直接查日志**：加载 `sprout` 工具组并调用 `sprout.read_logs`，无需用户代跑终端命令。默认读运行日志（`source="daemon"`），查安全审计用 `source="audit"`。结果带时区并按时间正序排列。先限定 `recent`（或带时区的 `start`、`end`）和 `keyword`，再用返回的 `call_id`、`work_id`、`session_id` 缩小范围。遇到 `truncated` 或 `scan_incomplete` 时缩小时间段，不能把截断当成没有记录。
  - 通话排查示例：`{"source":"daemon","recent":"2h","keyword":"voice audio stats"}`。
  - 审查排查示例：`{"source":"audit","recent":"30m","keyword":"authorization review"}`。
- **服务运行日志（终端兜底）**：`${SPROUT_HOME}/daemon.log`，仅当服务无法启动、对话工具不可用时在终端查看：
  - 查看最近 100 行：`sprout logs -n 100`
  - 实时跟踪：`sprout logs -f`
  - 守护进程启动失败、端口占用、上游请求异常可查此日志。启动前的配置解析错误看 CLI 标准错误输出。
- **安全审计日志**：默认 `${SPROUT_HOME}/logs/security/audit-YYYY-MM-DD.jsonl`，目录由 `security.storage.logs_dir` 指定。
  - 按 UTC 日期轮转，新文件权限 `0600`，打开当天日志时清理早于保留期限的文件。
  - 每行为 JSON，常见 `msg` 包括 `security service call`、`security provider response`、`approval classifier scores`、`security review finished`。
  - 任何日志级别均不记录待审正文、URL query、请求头值、Cookie、密钥或模型理由。

## 常见配置报错

| 报错特征 | 原因 | 处理方式 |
| --- | --- | --- |
| `config must be a private regular file (0600)` | 文件权限过宽、非普通文件或超过 1 MiB | 使用不超过 1 MiB 的普通文件并执行 `chmod 600` |
| `home must be a private directory (0700)` | `SPROUT_HOME` 权限过宽 | 执行 `chmod 700 "$SPROUT_HOME"` |
| `invalid configuration YAML, duplicate key, or unknown field` | YAML 语法错误、重复键、拼错字段或包含 `null`/别名/合并键 | 对照顶层分段修正键名并去掉 `null`、锚点别名 |
| `unknown settings key ...` | 在 `settings` 下写了 `SPROUT_*` 或 `sprout_*` 前缀 | 去掉前缀，使用小写 `snake_case`（如 `listen`） |
| `systemone base_url must be an origin without /v1 or any path` | `systemone` 的 `base_url` 带了 `/v1` 或其他路径 | 只保留协议、主机和端口，如 `http://127.0.0.1:8765` |
| `set the System One model only on model_providers.<id>` | 在 `security.<domain>` 下重复填了 `model` | 删掉安全域里的 `model`，只留在 `model_providers.<id>.model` |
| `thinking requires chat_completions` | 文本岗位对 `responses` 设了 `thinking` | 省略 `thinking` 字段 |
| `invalid review protocol, explicit model or thinking` | 审查协议或模型无效，或给 `responses`、`systemone` 审查设了 `thinking` | 核对协议和明确模型 ID，仅 `chat_completions` 可设 `thinking` |
| `roles requires main, background and summary references` | 已配置文本岗位但缺少三个必填岗位之一 | 补齐 `roles.main`、`roles.background`、`roles.summary` |
