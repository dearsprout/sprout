# 远程模型接入参考

## 支持的协议

每个 `model_providers.<id>` 条目只对应一种协议、一个地址和一套密钥。ID 须匹配 `^[a-z][a-z0-9_-]{0,63}$`。

| 类别 | `protocol` 枚举 | `base_url` 填写方式 |
| --- | --- | --- |
| 文本对话 | `chat_completions` | 基础地址，适配器自动追加 `/chat/completions` |
| 文本对话 | `responses` | 基础地址，适配器自动追加 `/responses` |
| 听写（`speech`） | `bailian-token-plan-asr` | 完整 HTTPS 请求地址 |
| 听写（`speech`） | `dashscope-asr`、`openai-asr` | 完整 WSS 请求地址 |
| 实时通话（`call`） | `bailian-token-plan-realtime`、`dashscope-omni`、`openai-realtime` | 完整 WSS 请求地址 |
| 语音播报（`synthesis`） | `bailian-token-plan-tts` | 完整 HTTPS 请求地址 |
| 图像生成（`image`） | `image_generation` | 完整 HTTPS 请求地址 |
| 视频生成（`video`） | `video_generation` | 完整 HTTPS 请求地址 |
| 判别审查（`security`） | `systemone` | 服务根地址（可带末尾 `/`，不含 `/v1` 等路径，也不能以 `?` 结尾），适配器自动追加 `/v1/systemone` |

地址约束：

- 公网端点必须使用 `https://`（WebSocket 协议使用 `wss://`）。
- 仅回环地址（`127.0.0.1`、`::1`、`localhost`）允许 `http://` 或 `ws://`。
- 禁止在 `base_url` 中写账号密码、查询参数（`?`）或 fragment（`#`）。

## 提供商字段

| 字段 | 适用范围 | 说明 |
| --- | --- | --- |
| `protocol` | 全部 | 上表所列协议枚举 |
| `base_url` | 全部 | 按上表填写，遵循协议地址约束 |
| `api_key` | 全部 | 本条目专属密钥，直接填原始密钥（不写 `Bearer ` 前缀），缺密钥的音频条目会被标记不可用 |
| `cache_control` | 仅 `chat_completions` | 布尔值，默认 `false`；仅在端点支持显式内容块缓存断点时设为 `true` |
| `models` | 文本、音频（可选） | 文本写对象数组：`name`、`inputs`（`text`/`image`）、`thinking`（`default`/`enabled`/`disabled`）、`context_window`、`max_output_tokens`、`force_tool`；音频写模型名字符串数组。省略时按岗位引用登记 |
| `model` | 仅 `systemone` 必填 | 指定服务端返回的唯一模型 ID，禁止 `auto`，且不能同时设 `models` |
| `concurrency` | 安全审查提供商 | 单域有效并发数 `1–32`，省略或填 `0` 均取 `1` |
| `queue_capacity` | 安全审查提供商 | 额外等待队列容量，范围 `0–4096`，默认 `0` |
| `voice` / `supported_voices` | 通话、合成 | `voice` 指定默认音色，合成岗位必须填写。`supported_voices` 仅用于通话 |
| `transcript_wait_ms` | 仅通话 | 助理首段转写等待用户转写时限，范围 `1–30000` 毫秒，默认 `3000` |
| `turn_detection` | 仅通话 | 自动轮次检测：`type`（默认 `server_vad`）、`threshold`、`silence_duration_ms`（200–6000）、`prefix_padding_ms`（0–2000，仅 OpenAI 声学和 Omni）、`eagerness`（仅 OpenAI `semantic_vad`） |
| `input_transcription_model` | 仅 `openai-realtime`、`dashscope-omni` | 通话连接内的用户 ASR 模型 ID |

密钥存放位置：

- 所有提供商密钥写入 `${SPROUT_HOME}/config.yaml`（权限 `0600`）中各自 `model_providers.<id>.api_key`，不要把密钥写进提示词、工作区文件或命令行历史。
- 同名提供商被环境变量 `SPROUT_MODEL_PROVIDERS` 覆盖时会整项替换，避免换了 `base_url` 却把旧密钥发给新端点。

## 对话模型配置示例

以下示例中的 `api_key` 均为占位符，实际部署时替换为对应服务签发的密钥：

```yaml
version: 1
model_providers:
  primary_chat:
    protocol: chat_completions
    base_url: https://api.example.com/v1
    api_key: REPLACE_WITH_TEXT_API_KEY
    # cache_control: true
    models:
      - {name: fast-model, inputs: [text, image], thinking: [default, enabled, disabled], force_tool: true}
      - {name: deep-model, inputs: [text], thinking: [default, enabled]}

  # 使用 Responses 协议的示例（岗位不可设 thinking）
  openai_responses:
    protocol: responses
    base_url: https://api.openai.com/v1
    api_key: REPLACE_WITH_OPENAI_API_KEY

  # 可选：听写、实时通话、播报按需独立建条目
  voice_realtime:
    protocol: bailian-token-plan-realtime
    base_url: wss://token-plan.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime
    api_key: REPLACE_WITH_VOICE_API_KEY
    voice: longanqian
    supported_voices: [longanqian]
    transcript_wait_ms: 3000
    turn_detection:
      type: server_vad
      threshold: 0.6
      silence_duration_ms: 1100

roles:
  main:
    provider: primary_chat
    model: fast-model
    thinking: disabled
    timeout: 120s
  background:
    provider: primary_chat
    model: deep-model
    thinking: enabled
    timeout: 180s
  summary:
    provider: primary_chat
    model: fast-model
    thinking: disabled
    timeout: 30s
  # call:
  #   provider: voice_realtime
  #   model: qwen-audio-3.0-realtime-plus
```

注意：

- 若把某个岗位切换到 `responses` 协议，必须省略该岗位的 `thinking` 字段。
- 文本岗位单次 `timeout` 允许范围是 `1s` 到 `5m`。

## 远程 System One 审核服务

远程审核服务按 System One API（`POST /v1/systemone`）接入。Sprout 仅向该端点发送 Bearer 凭据，且不跟随 HTTP 重定向。

```yaml
version: 1
model_providers:
  remote_decision:
    protocol: systemone
    base_url: https://api.jevstyle.com   # 仅填 HTTPS 根地址，自动追加 /v1/systemone
    model: jev-style-2b-decision-v4      # 必须与服务端返回模型 ID 完全一致
    api_key: REPLACE_WITH_SYSTEMONE_KEY  # 仅填密钥，不含 Bearer 前缀
    concurrency: 1                       # 1–32
    queue_capacity: 16                   # 0–4096

security:
  approval:
    model:
      enabled: true
      provider: remote_decision          # System One 不在此处写 model
      queue_timeout: 2s
      inference_timeout: 5s
      scores:
        allow_threshold: 0.8
        min_margin: 0.5
    on_model_error: human
    on_uncertain: human
    sensitive_actions: human
```

使用边界：

- `security.approval` 使用 `allow`、`deny`、`ask_user`，按真实概率检查 `allow_threshold` 和 `min_margin`。
- `security.content_safety`、`security.network_egress` 和 `security.prompt_injection` 均支持 `systemone`，使用 `allow`、`deny`、`uncertain`。`uncertain` 按所在域的 `on_error` 处理。
- `security.prompt_injection` 使用 `systemone` 时，服务端上下文超限不截断，按 `on_error` 处理（默认 `quarantine`，可设 `block`）。
- 启用远程审核服务意味着待审材料和审查政策会发往对方服务器，切换前须确认服务可信并保持 HTTPS。

## 生成式安全审查

选择生成式审查时，在对应安全域内引用 `chat_completions` 或 `responses` 提供商，并填写明确模型 ID（禁止 `auto`）。下例使用上文的 `primary_chat`。

```yaml
security:
  content_safety:
    enabled: true
    provider: primary_chat
    model: fast-model                    # 禁止填 auto
    thinking: disabled                   # 仅 chat_completions 允许
    targets:
      model_input: true
      model_reasoning: false
      model_output: true
      tool_input: false
    queue_timeout: 3s
    inference_timeout: 20s
    on_error: hold
    on_finding: block
```

生成式审批仅识别严格 JSON 中的 `allow`、`deny`、`ask`，不使用 `scores` 阈值。配置修改完成后执行 `sprout doctor` 校验并 `sprout restart` 生效。
