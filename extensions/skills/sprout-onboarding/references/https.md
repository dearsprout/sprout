# 网页 HTTPS 设置

网页只有在 HTTPS 下才能使用麦克风，影响网页的通话和语音输入。iPhone 和 Mac 应用不受影响，不需要设置。用户在网页点击通话或语音输入时，界面会引导到聊天里请助理帮忙设置。

开始前先调用 `setup.get_status`，读取 `https` 字段：是否开启、`url`（HTTPS 地址）、`certificateUrl`（证书下载地址）、`fingerprint`（SHA-256 指纹）和 `expiresAt`。如果已经开启，直接协助用户装证书或排查，不重复开启。

## 帮用户选方案

先按用户的使用情况给出建议，大多数人选方案一。用一两句话说清差别，不罗列技术细节：

- **方案一（内置证书）**：只在家里或公司局域网用。开启后，在要用网页的设备上装一次证书就能用。
- **方案二（自己的域名和正式证书）**：想在外网用，或者不想在设备上装证书、会一点运维。在 Sprout 前面放反向代理，由代理拿正式证书。

给普通用户看的话用日常词（可以用「证书」），少用网络术语。

## 方案一：内置证书

### 开启

调用 `setup.set_https`（`enabled=true`），用户在界面确认后立即生效，不用重启。原来的 HTTP 地址照常可用，端口不变，只把地址开头换成 `https://`。

### 设备信任步骤

每台要用网页的设备都要下载并信任一次证书。**用户在哪台设备上操作，就只给那台设备的步骤**，避免一次列出所有平台：

- **iPhone、iPad**：用 Safari 打开 `certificateUrl` 并允许下载；到「设置」顶部的「已下载描述文件」安装；再到「设置 › 通用 › 关于本机 › 证书信任设置」打开这张证书的完全信任。两步缺一不可。
- **Mac**：下载后双击，加入钥匙串「登录」；双击这张证书，在「信任」里把「使用此证书时」设为「始终信任」。
- **Windows**：双击证书，点「安装证书」，选「本地计算机」或「当前用户」，存放到「受信任的根证书颁发机构」。
- **Android**：在「设置」里搜索「CA 证书」安装。各品牌菜单略有不同，安装后系统会提醒网络可能受监控，属于正常提示。
- **Firefox**：可能需要在 Firefox 自己的设置里单独导入证书。

装好后请用户完全退出并重新打开浏览器，再用 `https://` 地址访问。

### 安全说明和关闭

- 这张证书只能用于局域网和本机地址，不能冒充公网网站；私钥只留在运行 Sprout 的电脑上。
- 证书经 HTTP 下载。用户在意安全时，可请用户核对设备里的证书指纹与 `fingerprint` 是否一致。
- 运行 Sprout 的电脑局域网 IP 变化后，不用重新信任证书，换新的 `https://` 地址访问即可。
- 提醒用户不要把证书发给不需要的人。
- 不想用了，调用 `setup.set_https`（`enabled=false`，需界面确认）关闭，并请用户在各设备上删除这张证书。

## 方案二：自己的域名和正式证书

由反向代理（nginx、Caddy 等）持有正式证书，把请求转发到 Sprout 的 HTTP 监听地址。提醒用户**不要把 Sprout 的 HTTP 端口直接映射到公网**。

涉及修改 `config.yaml` 时，由用户自行操作或按 `sprout-operations` 技能处理，助理不擅自改监听地址。

### 配置步骤

1. **域名解析**：把域名解析到反向代理所在机器的 IP。
2. **申请证书**：给域名申请正式证书；家里没有公网 80 端口时，可用 DNS 验证申请。
3. **配置反向代理**：代理转发到 Sprout 的 HTTP 地址，必须保留原始 `Host`，清除客户端带来的转发头（如 `Forwarded` 和多余的 `X-Forwarded-*`）后重建 `X-Forwarded-Host`、`X-Forwarded-Proto`、`X-Forwarded-For`，每个头只留一个值（依次为原始 Host、`https`、单个客户端 IP）。同时支持 WebSocket 升级、关闭流式缓冲、加长超时并放宽上传大小。
4. **配置 Sprout**：在 `config.yaml` 增加 `external_access`：
   - `public_origin`（必填）：小写 HTTPS 地址，省略 443 端口，不带路径、查询或片段（如 `https://sprout.example.com` 或 `https://sprout.example.com:8443`）。
   - `trusted_proxies`（必填）：反向代理的字面 IP 列表，不能写域名或网段（同机部署写 `["127.0.0.1"]`）。
   - `lan_origin`、`lan_cidrs`（可选，成对填写）：局域网入口须与公网同主机、不同端口；网段填对齐边界的私网 CIDR。只开公网入口时两项都省略。
5. **生成访问令牌**：在 Sprout 主机终端运行 `sprout access-token`（默认输出 JSON 时加 `--json=false`），把返回的令牌妥善保存。后续更换用 `sprout access-token rotate`。
6. **校验重启**：运行 `sprout doctor` 检查配置，再执行 `sprout restart`。打开域名确认出现登录页，输入令牌登录后测试聊天流式输出、通话和上传。

### nginx 配置示例

以下示例假设 nginx 与 Sprout 同机运行，且 Sprout 监听 `127.0.0.1:8780`。Sprout 监听局域网 IP 时，`proxy_pass` 和 `trusted_proxies` 都改用这个 IP。分机部署时，`proxy_pass` 填 Sprout 的局域网 HTTP 地址，`trusted_proxies` 填 nginx 所在机器的局域网 IP：

```nginx
# 放在 http 块内，处理 WebSocket 升级
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    server_name sprout.example.com;

    ssl_certificate     /path/to/fullchain.pem;
    ssl_certificate_key /path/to/privkey.pem;

    # Sprout 单文件和视频上传上限为 32 MiB，留出表单余量
    client_max_body_size 40m;

    location / {
        proxy_pass http://127.0.0.1:8780;
        proxy_http_version 1.1;

        # 保留原始 Host，清除客户端转发头后重建单值转发头
        proxy_set_header Host               $http_host;
        proxy_set_header X-Forwarded-Host   $http_host;
        proxy_set_header X-Forwarded-Proto  https;
        proxy_set_header X-Forwarded-For    $remote_addr;
        proxy_set_header Forwarded          "";
        proxy_set_header X-Forwarded-Port   "";
        proxy_set_header X-Forwarded-Prefix "";

        # WebSocket 升级
        proxy_set_header Upgrade    $http_upgrade;
        proxy_set_header Connection $connection_upgrade;

        # 流式输出和长连接：关闭缓冲，加长超时
        proxy_buffering    off;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
```

## 验证和排查

- 助理无法替用户点系统的信任开关，也不能保证已经装好。完成后请用户用 `https://` 地址打开网页，再点一次通话验证。
- 浏览器提示「不安全」时，按顺序检查：证书是否已安装、是否打开了完全信任（iPhone 和 iPad 重点核对第二步）、地址里的 IP 是否与当前电脑一致、装完后是否完全退出并重开了浏览器。不要教用户长期跳过安全警告。

## 对话示例

> 用户：网页点通话提示要开 HTTPS，帮我弄一下。
> 动作：调 `setup.get_status`，看到 `https` 未开启。
> 回复：网页要用麦克风，浏览器要求走 HTTPS。如果你平时只在家里或公司局域网用，建议直接开内置证书，开完在当前设备上装一次证书就行；如果你想在外面也能访问，或者自己有域名，可以配反向代理。你主要是局域网用吗？
> 用户：就在家里用，现在拿的是 Mac。
> 动作：调 `setup.set_https`（`enabled=true`），用户在界面确认后返回 `url` 和 `certificateUrl`。
> 回复：已经开启了。接下来在你的 Mac 上装一次证书：先下载这个证书文件（附上 `certificateUrl`），双击加入钥匙串「登录」，再双击它，在「信任」里把「使用此证书时」改成「始终信任」。改完后完全退出浏览器重新打开，访问这个地址（附上 `url`），再点一次通话试试看。
