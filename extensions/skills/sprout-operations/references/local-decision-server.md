# 本机审核模型部署参考

本文以独立判别服务 `sprout-decision-server` 为例，说明在 Apple Silicon 上部署 System One 审核服务并接入 Sprout 的完整流程。

## 运行前提

- 平台：Apple Silicon（macOS arm64），锁文件 `requirements.lock` 面向 macOS arm64。
- 工具：已安装 `uv` 和 Python 3.12（锁环境使用 `3.12.11`）。
- 网络：首次安装依赖和下载模型需要联网；服务启动后通过 `start.sh` 强制离线运行（`HF_HUB_OFFLINE=1`、`TRANSFORMERS_OFFLINE=1`）。
- `sprout-decision-server` 目前仅存于本机私有仓库，没有公开下载地址。以下步骤假定已有源码，下载命令只获取依赖和模型。仓库路径示例使用 `$HOME/workspace/projects/sprout-decision-server`，按本机实际目录替换。

## 安装依赖

在 `sprout-decision-server` 仓库根目录执行：

```sh
cd "$HOME/workspace/projects/sprout-decision-server"
uv venv --python 3.12.11
uv pip sync --require-hashes requirements.lock
uv pip check
```

## 准备模型快照

方式一：联网拉取固定版本快照（revision `e5c38789ea0b7e252fa88ae69e5dfd5b28c3da4a`，下载 13 个运行必需文件，逐项核对 SHA-256 后逐文件原子替换到 `models/<revision>/`）：

```sh
.venv/bin/python -B artifacts.py
```

方式二：从本机已有同 revision 快照导入（源目录须与目标在同一文件系统，含共享文件和 `8bit/`；仅建硬链接，更新前须先停服，禁止就地改写硬链接内容；跨卷请改用方式一）：

```sh
.venv/bin/python -B artifacts.py --from-dir "/path/to/snapshot"
```

校验模型完整性并运行自带测试：

```sh
.venv/bin/python -B artifacts.py --check
.venv/bin/python -B -m unittest -v
```

需要前台试跑时可执行 `./start.sh`（默认 `--host 127.0.0.1 --port 8765 --idle-seconds 600`），确认无报错后按 `Ctrl-C` 停止，再安装常驻代理。

## 可选鉴权

- 仅本机回环调用时可不设密钥。
- 如需开启 Bearer 鉴权，在 `sprout-decision-server` 仓库根目录创建 `.api-key`（权限 `0600`，单行非空可打印 ASCII 密钥，不含空格），重启服务后对 `/v1/models` 和 `/v1/systemone` 生效；`/healthz` 不要求密钥。
- 监听地址不在 `127.0.0.1`、`localhost`、`::1` 之列时强制要求 `.api-key`，并须经 HTTPS 反向代理对外提供，代理转发时将 `Host` 设为本机监听地址。密钥不进 Git、launchd plist 或命令行参数。

## 常驻服务管理

确保已停止手动运行的 `./start.sh`，然后执行：

```sh
cd "$HOME/workspace/projects/sprout-decision-server"
./install-agent.sh
```

`install-agent.sh` 会自动完成：

1. 运行 `artifacts.py --check` 校验模型文件。
2. 生成并语法检查 `$HOME/Library/LaunchAgents/local.sprout-decision-server.plist`（执行绝对路径 `start.sh`，工作目录固定在仓库根，`RunAtLoad` 和 `KeepAlive` 开启，`ThrottleInterval` 为 10 秒，标准输出丢弃，错误输出写入仓库下的 `service.log`）。
3. 停止旧任务、重新 `launchctl bootstrap` 加载，并轮询 `http://127.0.0.1:8765/healthz` 直到返回 `status=ok` 和模型 ID。

日常管理命令：

```sh
# 查看代理状态
launchctl print "gui/$(id -u)/local.sprout-decision-server"

# 重启服务
launchctl kickstart -k "gui/$(id -u)/local.sprout-decision-server"

# 临时停用
launchctl bootout "gui/$(id -u)/local.sprout-decision-server"

# 恢复并等待就绪
./install-agent.sh
```

运行特性：

- 模型在单一 MLX 线程内串行加载、推理和卸载，不能把 Uvicorn 扩为多进程。
- 空闲满 `--idle-seconds`（默认 600 秒）后自动释放模型和 MLX 缓存，进程保持运行，下次请求到来时自动重载。
- 移动仓库目录后，须重新创建 `.venv` 并重新运行 `./install-agent.sh`。

## 健康检查

```sh
curl --noproxy '*' -fsS http://127.0.0.1:8765/healthz
curl --noproxy '*' -fsS http://127.0.0.1:8765/v1/models
```

核对要点：

- `/healthz` 返回 `status=ok`、`backend=mlx`、`model=jev-style-0.8b-decision-v3`；空闲卸载后 `loaded=false` 属正常状态。
- 启用 `.api-key` 时，访问 `/v1/models` 和 `/v1/systemone` 需附带 `Authorization: Bearer <key>` 请求头。不要把真实密钥写入命令行。

最小 System One 推理自测：

```sh
curl --noproxy '*' -fsS http://127.0.0.1:8765/v1/systemone \
  -H 'Content-Type: application/json' \
  -d '{"model":"jev-style-0.8b-decision-v3","state":"Where is my parcel?","questions":{"team":{"type":"choice","instructions":"Which team should help?","criteria":{"shipping":null,"billing":null}}}}'
```

正常返回包含 `model`、`backend: "mlx"` 以及 `answers.team` 下的 `choice`、`confidence` 和完整 `probabilities`。

## 接入 Sprout

在 `${SPROUT_HOME}/config.yaml` 中添加提供商并在 `security.approval.model` 中引用（下例按默认策略展示，已有阈值和回退规则保持不变）：

```yaml
model_providers:
  local_decision:
    protocol: systemone
    base_url: http://127.0.0.1:8765       # 自动追加 /v1/systemone，不要写 /v1
    model: jev-style-0.8b-decision-v3     # 必须与 /v1/models 返回的 ID 一致
    # api_key: REPLACE_WITH_LOCAL_KEY     # 仅在配置了 .api-key 时填写
    concurrency: 1                        # 单线程 MLX 建议保持 1
    queue_capacity: 16

security:
  approval:
    model:
      enabled: true
      provider: local_decision
      queue_timeout: 2s
      inference_timeout: 5s
      scores:
        allow_threshold: 0.8
        min_margin: 0.5
    on_model_error: human
    on_uncertain: human
    sensitive_actions: human
```

校验并重启 Sprout：

```sh
chmod 600 "$HOME/Library/Application Support/sprout/config.yaml"
sprout doctor
sprout restart
```

## 验证审核生效

1. 在 Sprout 前台发起一次需要模型评估的操作（例如用交互浏览器打开未命中预置、人工规则或现有授权的普通网站，或在 `exec` 为 `ask` 时通过前台文字聊天触发只读命令）。
2. 检查当天安全审计日志（以下按 macOS 默认目录、已开启审计且级别为 `info` 或 `debug` 举例）：

```sh
tail -n 20 "$HOME/Library/Application Support/sprout/logs/security/audit-$(date -u +%F).jsonl"
```

3. 核对关键日志条目：
   - `msg: "security service call"`：`protocol` 为 `"systemone"`、`requested_model` 为 `"jev-style-0.8b-decision-v3"`、`error_kind` 为 `""`（空字符串表示调用成功）。
   - `msg: "security provider response"`：`returned_model` 与配置一致。
   - `msg: "approval classifier scores"`：包含 `answer`、`allow_probability`、`deny_probability`、`ask_probability`、`margin`、`outcome` 和 `reason`。

## 异常表现

- **网站审批回退**：模型返回 `deny` 时直接阻断。调用失败按 `on_model_error` 处理，返回 `ask` 或 `allow` 未达到任一阈值时按 `on_uncertain` 处理。两项默认均为 `human`（转人工），可设为 `block`（阻断）。
- **后台静默任务**：派发时先核对授权和已有审批。仍需等待人工审批时拒绝该操作（`background_approval_unavailable`），不创建审批卡片。
- 前台聊天、通话交办和用户安排的后台任务可使用 `process.exec`。后台每次询问档不执行命令，自动和完全访问档仅白名单免审，其余需模型明确放行。拿不准、超时或故障都拒绝，不等待人工确认。
- **敏感网站操作**：密码、上传、发送、发布、购买、账号修改等敏感操作由 `sensitive_actions` 决定（默认 `human`），不走审批模型自动放行。

## 审计错误码排查

从默认的 `${SPROUT_HOME}/logs/security/audit-YYYY-MM-DD.jsonl` 中查看 `security service call` 的 `error_kind` 字段。System One 收到非 200 响应时记为 `http_<状态码>`，包括未跟随的重定向。

| `error_kind` | 常见原因 | 排查步骤 |
| --- | --- | --- |
| `connection_refused` | 本机审核服务已停服或监听端口不一致 | 运行 `launchctl print "gui/$(id -u)/local.sprout-decision-server"`、`curl --noproxy '*' http://127.0.0.1:8765/healthz`；检查 `sprout-decision-server/service.log` |
| `connection_failed` | 连接中断或 DNS/TLS 异常 | 检查 `base_url` 协议、主机和证书 |
| `http_401` | 服务端启用了 `.api-key`，Sprout 未填或填错 `api_key` | 核对 `.api-key` 与 `config.yaml` 中 `api_key`（只填密钥本身，不加 `Bearer `），修改后重启 Sprout |
| `http_403` / `http_415` | Host 不受信任、带有 Origin 请求头或压缩编码不支持 | 检查反向代理的 Host、Origin 和 Content-Encoding |
| `http_429` | MLX 单线程推理正忙（返回 `busy`） | 将 `model_providers.local_decision.concurrency` 保持为 `1`，视负载调整 `queue_capacity` |
| `http_400` / `http_413` / `http_422` | 超过上下文上限（25,600 tokens）或问题头上限（2,048 tokens）、压缩前后任一载荷超 32 MiB 或请求结构不合法 | 确认未向判别服务发送超大文本，核对安全域配置 |
| `http_500` | 推理失败（`inference_failed`）或内部错误（`internal_error`） | 检查 `sprout-decision-server/service.log` 和模型完整性（`.venv/bin/python -B artifacts.py --check`） |
| `model_mismatch` | 服务返回模型 ID 与 `model_providers.<id>.model` 不一致 | 对比 `/v1/models` 返回值与 `config.yaml` |
| `invalid_response_size` | 读取响应失败或响应体超过 64 KiB | 检查传输和响应体大小 |
| `invalid_decision` | JSON 解析失败、缺少 `answers.review`、非 `choice` 或概率分布异常 | 确认目标端点遵循 System One 响应协议 |
| `queue_full` / `queue_timeout` | 并发等待队列满或排队超过 `queue_timeout` | 核对是否有突发并发，检查 `queue_capacity` 和 `queue_timeout` |
| `inference_timeout` | 推理（或空闲后冷重载）超过 `inference_timeout` | 观察审计里的 `inference_ms` 和本机内存/CPU 压力 |

通用错误分类还包括 `cancelled`（调用取消）、`timeout`（超时）和 `provider_failed`（未归类的提供商错误）。排查时不需要也不应该在日志中打印待审正文或密钥。
