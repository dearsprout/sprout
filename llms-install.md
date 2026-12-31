# Sprout 安装说明（供 AI 助手执行）

> `<发布地址>` 是占位符，发布时会替换为实际 HTTPS 地址（形如 `https://...`）。如果你看到的仍是 `<发布地址>`，先向用户询问实际发布地址，拿到后再继续执行。

全程不使用 `sudo`；不得索要、读取、代填或在聊天中显示任何 API 密钥、密码、令牌或登录信息；脚本校验失败时不得跳过校验。

## 1. 开始前检查

```sh
uname -s -m
if command -v sprout >/dev/null 2>&1; then command -v sprout; elif [ -x "$HOME/.local/bin/sprout" ]; then echo "$HOME/.local/bin/sprout"; else echo not_installed; fi
```

- 成功判断：第一行为 `Darwin arm64`（Apple 芯片 macOS）或 `Linux x86_64` / `Linux amd64`。
- 失败处理：其他系统或架构暂不支持，直接告知用户并停止。
- 已安装处理：第二行输出了程序路径时不要重装，跳到「7. 升级、停止、卸载」走升级流程。

向用户确认需求，只问这两件事：

1. 是否在登录系统时自动启动 Sprout（开机自动启动）。
2. 只在本机使用，还是局域网内其他设备也要访问。

## 2. 安装

按用户选择以非交互方式运行安装脚本。必须显式传入 `--yes`（开启开机自动启动）或 `--no-autostart`（不开启），防止脚本在终端等待输入：

```sh
# 本机使用 + 开机自动启动
curl -fsSL <发布地址>/install.sh | sh -s -- --yes

# 本机使用 + 不开机自动启动
curl -fsSL <发布地址>/install.sh | sh -s -- --no-autostart

# 局域网或跨网访问（推荐 0.0.0.0:8780 监听全部 IPv4 网口；也可填任意本机单播 IPv4，如 192.168.x.x、30.x.x.x、100.64.x.x；默认开启密钥登录）
curl -fsSL <发布地址>/install.sh | sh -s -- --yes --listen 0.0.0.0:8780
```

可选参数：`--dir <绝对路径>`（默认 `~/.local/bin`）、`--version <版本号>`、`--no-start`、`--release-url <发布地址>`（仅脚本提示「未设置发布地址」时补充）。

- 成功判断：输出 `Sprout <版本号> 已安装到 ...`，随后打印访问地址并退出码为 `0`。
- 失败处理：脚本会自动校验发布清单、文件大小、SHA-256 和版本信息；任何校验失败立即停止并报告原因，不得跳过校验或改用未确认来源。若提示「已有配置，无法覆盖监听地址」，改按第 5 节修改配置。

## 3. 启动检查

当前 shell 找不到 `sprout` 时，改用 `"$HOME/.local/bin/sprout"`（或 `--dir` 指定的路径）执行下列命令：

```sh
sprout status --check --json
sprout version --json
sprout autostart status --json
```

- 成功判断：`status --check --json` 退出码为 `0`，`ready` 为 `true`，输出包含 `url`（开启 HTTPS 时另含 `httpsUrl`）。记录版本号、访问地址和自启动状态，将访问地址告诉用户。
- 失败处理：退出码为 `3`（服务未运行）时先执行 `sprout start` 再复查；仍未就绪则运行 `sprout logs -n 50` 并按第 6 节排查。首次安装尚未在界面配置模型前，`sprout doctor` 中 `modelConfiguration` 为 `false` 属正常情况。

## 4. 首次配置

- 请用户在浏览器打开第 3 节得到的访问地址。空白主聊天会显示模型配置卡片，由用户在界面选择本机已登录的智能体，或选择模型提供商并填写 API 密钥。
- AI 不得索要、读取、代填或在聊天中展示任何密钥、密码、令牌或登录信息，全部由用户在 Sprout 界面自己填写。
- 浏览器依赖无需提前单独安装。配好模型后，在聊天中请助理启用浏览器即可自动探测本机 Chrome / Chromium，找不到时自动下载适配当前平台的内置浏览器。

## 5. 局域网访问和 HTTPS

```sh
# 已有配置改监听地址：先查配置目录，修改 <state>/config.yaml 中的 settings.listen
sprout paths
sprout config
sprout stop && sprout start

# 局域网 IP 上使用网页通话或听写时，开启内置 HTTPS 并查看证书信息
sprout https enable
sprout https status
```

- 适用时机：其他设备访问可监听 `0.0.0.0:8780`（推荐，换网免改配置，IPv4 优先）或通过 `sprout interfaces` 选定具体 IPv4 网口（支持 `192.168.x`、`30.x`、`100.64.x` 等单播地址，优先选 IPv4 而非虚拟 IPv6）。非本机监听默认开启密钥登录：请用户在自己的交互式终端运行 `sprout access-token`（AI 不得代跑或读取令牌），再运行 `sprout start`；如需在 iOS/macOS 客户端用令牌登录或开启网页通话/听写，请同时运行 `sprout https enable`。若用户明确要求可信局域网免登，可在 `<state>/config.yaml` 设置 `settings.auth: off`。不要只设临时 `SPROUT_LISTEN`，自启动托管不读取终端环境变量。
- 成功判断：`https status` 显示 `HTTPS 已开启`，并给出 `访问地址`、`证书下载`、`CA SHA-256`、`CA 有效期至`。把证书下载地址和指纹发给用户，由用户在每台设备上打开 `http://<私网IP>:8780/certificate/sprout-ca.cer`，核对指纹一致后信任「Sprout 本机证书」，再用 `https://` 地址打开页面。AI 不得替用户向系统钥匙串写入证书。
- 失败处理：若提示本机 CA 文件损坏或权限异常，先检查 `<state>/tls/`；确需更换 CA 时，征得用户同意后运行 `sprout https reset`（各设备须重新信任）。

## 6. 常见问题

- **端口占用**：`sprout logs -n 50` 显示端口已被占用。程序已经装好，不要重跑安装脚本。先执行 `sprout init-listen 127.0.0.1:<新端口>`；若提示「已有配置」，修改 `<state>/config.yaml` 的 `settings.listen`。然后执行 `sprout start`。
- **PATH 找不到命令**：安装脚本不修改 shell 配置文件。先用 `"$HOME/.local/bin/sprout"` 执行命令，并把 `export PATH="$HOME/.local/bin:$PATH"` 交给用户加入 shell 配置。
- **下载失败或校验失败**：核对发布地址（须 HTTPS，不能残留 `<发布地址>` 占位符）和网络连通性；校验不通过时直接报告，不得跳过校验。
- **服务未就绪**：依次执行 `sprout config`、`sprout logs -n 50`、`sprout status --check --json` 查看日志与配置错误。安装时提示「未能开启自动启动」不影响使用：程序已装好，用 `sprout start` 启动，并告诉用户登录后需要手动启动。

## 7. 升级、停止、卸载

```sh
# 升级（保留配置、数据和自启动设置）
sprout update --check --json
sprout update

# 停止、重启
sprout stop
sprout restart

# 卸载程序（默认保留数据、工作区和缓存）
sprout autostart disable
sprout stop
rm "$HOME/.local/bin/sprout"
```

- 成功判断：`sprout update` 退出码为 `0` 且 `sprout version --json` 显示新版本；卸载后程序文件已删除，数据目录保持不变。自定义安装目录时删除对应目录的 `sprout`。
- 失败处理：升级中断时运行 `sprout start` 自动恢复；若提示「未设置发布地址」，补充 `--release-url <发布地址>`。
- 删除数据：默认保留全部数据。仅在用户明确要求删除数据时，先执行 `sprout paths` 查出 `state`（配置、数据库、证书）、`workspace`（工作区、记忆、产物）、`cacheRoot`（缓存）的实际路径，逐项向用户说明删除范围，得到明确确认后再删除。

## 8. 完成后汇报

用一小段话向用户汇报以下四项：

- 已安装的 Sprout 版本号。
- 访问地址（开启 HTTPS 时同时给出证书下载地址、CA SHA-256 指纹和 HTTPS 访问地址）。
- 是否已开启开机自动启动。
- 下一步：打开访问地址，在界面选择本机已登录的智能体或填写模型提供商密钥。
