# Sprout

Sprout 是在自己电脑上运行的个人助理。它能聊天、执行任务、定时提醒和跟进，也能浏览网页、制作小应用、整理每日动态。会话、记忆和文件都保存在你的电脑上。模型由你选择，处理请求时，相关内容会发送给你配置的模型服务。

![Sprout 桌面端规划苏州行程，手机端查看行程并打卡](assets/sprout-readme.png)

## 安装

支持 Apple 芯片的 macOS 和 x86_64 Linux。安装后在电脑或手机浏览器中使用。

**一行命令安装**

```sh
curl -fsSL https://github.com/dearsprout/sprout/releases/latest/download/install.sh | sh
```

**交给 AI 助手安装**

把下面这句话发给能执行命令的 AI 助手，它会按 [llms-install.md](llms-install.md) 完成安装并启动：

```text
读取 https://github.com/dearsprout/sprout/releases/latest/download/llms-install.md，按里面的步骤帮我安装并启动 Sprout。
```

程序安装到 `~/.local/bin/sprout`，无需管理员权限。终端安装会询问是否在登录时自动启动，直接回车同意。若提示补充 PATH，复制输出的那一行即可。

启动后打开终端显示的地址，按引导选择模型。其余功能可以边用边设置，直接在聊天里请助理帮忙即可。

**Mac 应用**

Mac 用户可以在[发布页](https://github.com/dearsprout/sprout/releases/latest)下载 Sprout 应用（macOS 15 及以上）。它提供独立窗口、全局快捷键和快速聊天，需要连接已安装的 Sprout 服务。

目前没有提供 iPhone 应用。

## 更新和卸载

运行 `sprout update` 安装更新，`sprout update --check` 只查看是否有新版本。也可以重新运行安装命令。更新会等待正在进行的工作结束。若更新中断，运行 `sprout start` 恢复。

卸载时关闭自动启动、停止服务，再删除程序。自定义安装目录时替换最后一行路径。

```sh
sprout autostart disable
sprout stop
rm "$HOME/.local/bin/sprout"
```

卸载不会删除你的数据。运行 `sprout paths` 可以查看数据、缓存和工作区的位置，请在删除程序前运行。

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `sprout start` / `sprout stop` / `sprout restart` | 启动、停止、重启服务 |
| `sprout ui` | 在浏览器中打开 Sprout |
| `sprout status` | 查看运行状态 |
| `sprout chat [TEXT]` | 发送一条消息并等待回复 |
| `sprout logs` | 查看日志 |
| `sprout doctor` | 检查配置和数据库 |
| `sprout autostart enable` / `disable` | 开启或关闭登录时自动启动 |

其他命令和参数见 `sprout --help`。

## 从其他设备访问

默认只能在本机访问。要在手机或其他电脑上使用，将 `SPROUT_LISTEN` 设为本机的局域网地址，也可以在 `config.yaml` 的 `settings.listen` 中设置：

```sh
sprout stop
SPROUT_LISTEN=192.168.1.6:8780 sprout start
```

- **安全提示**：局域网内能打开这个地址的设备无需登录即可使用 Sprout，只在可信网络中开启，不要把端口直接映射到公网。
- **语音功能**：手机浏览器需要 HTTPS 才能使用麦克风。运行 `sprout https enable` 开启，再按 `sprout https status` 的提示在设备上安装证书。
- **外网访问**：需要自备 HTTPS 反向代理并启用访问令牌，可以在聊天里请助理帮忙设置。

## 从源码构建

本仓库包含服务端和网页端的源码。Mac 应用只提供安装包，源码暂未公开。

需要 Node.js 24、npm 和 Go 1.25 或更新版本：

```sh
npm --prefix webui ci
npm --prefix webui run build
go build ./cmd/sprout
```

这样构建的程序能读取纯文本和图片，不能提取 PDF、办公文档和电子书的文字。需要完整功能时，先[安装 Rust](https://rustup.rs) 1.88 或更高版本，再打包：

```sh
scripts/build-server-package --version 0.1.0 --target "$(go env GOOS)-$(go env GOARCH)"
```

不安装 Rust 时可以加 `--without-document-reader`。

运行测试：

```sh
npm --prefix webui test
go vet ./...
go test ./...
python3 scripts/check-architecture.py
```

## 反馈

遇到问题或有建议，请[提交 issue](https://github.com/dearsprout/sprout/issues)。提交日志前先检查内容，去掉个人信息和密钥。

## 许可

Sprout 源码公开，禁止商用，采用 [PolyForm Noncommercial License 1.0.0](LICENSE)。Mac 应用的安装包按同一许可证提供。

- **可以**：个人使用、学习研究、修改和分享。学校、公益机构、公共研究机构和政府机构也可以使用。分享时须附上许可证和其中的 `Required Notice`。
- **商业用途**：须先取得授权，请通过 [issue](https://github.com/dearsprout/sprout/issues) 联系。

以上是简要说明，以许可证原文为准。随程序分发的第三方组件及其许可见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
