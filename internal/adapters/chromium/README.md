# Chromium 执行器

每个窗口启动一个系统或实例私有目录中的 Chrome 或 Chromium 进程，使用独立的临时资料目录。支持 macOS 和 Linux。Linux 上浏览器需要能在运行账号下使用自身沙箱。启动和动作中的浏览器错误会返回给 Sprout，窗口关闭时会回收进程、代理和资料目录。CDP 走进程内的匿名管道。 [Chromium CDP 管道](https://chromium.googlesource.com/chromium/src/+/main/content/browser/devtools/devtools_pipe_handler.cc)

daemon 持有实例锁后，从私有的 `SPROUT_HOME/browser-profiles` 读取 Sprout 记录的浏览器进程组。重启清理等进程组退出后再移除资料和记录。仍存活或无法确认的进程组会保留资料，等待后续启动时清理。

窗口访问 HTTP 的 80 端口和 HTTPS 的 443 端口，回环代理校验每条新连接的解析结果，再连接已验证的 IP。重定向和子资源也经过代理。浏览器启动参数移除隐式的回环绕行规则，关闭 QUIC，限制 WebRTC 的非代理 UDP。私网、本机接口、链路本地及保留地址均被拒绝。默认直连使用显式网络出口配置并校验公网地址；配置可信代理时由代理解析和隔离目标，不隐式回退。 [Chromium 代理行为](https://chromium.googlesource.com/chromium/src/+/show/main/net/docs/proxy.md)

观察返回当前顶层文档的标题、正文和常用控件。点击和文本输入由浏览器派发。窗口换手或尺寸改变后，旧引用失效。截屏按当前视口输出 PNG。浏览器禁止下载，密码框、文件选择和子框架中的控件无法由助理操作。新标签/弹窗配置导航守卫及 UA 后接入同一窗口，最多 12 个标签。

浏览器还会运行网页本身的脚本，并可向符合地址限制的公网服务发出请求。隔离依靠浏览器自身的沙箱、独立资料目录和启动时的网络限制。站点之间的导航授权、窗口归属和操作者检查由上层管理。

已授权页面可以加载不同公网来源的 CSS、脚本、图片、字体、XHR、嵌入文档及其他资源，不设 CDN 白名单。出站代理仍拒绝本机、私网、保留地址及未允许端口。CDP Fetch 对每个标签的顶层导航单独校验该标签授权来源；跨域新标签不能借父页授权访问目标。页面正文和控件引用只从当前已授权顶层文档返回。[Chrome DevTools Fetch](https://chromedevtools.github.io/devtools-protocol/tot/Fetch/)

默认 UA 来自实际 Chromium 的 `Browser.getVersion`，只把 `HeadlessChrome/` 改为 `Chrome/`，版本不写死；Client Hints 使用实际版本、宿主平台与架构。`SPROUT_BROWSER_USER_AGENT` 可配置完整字符串，限制 2048 字节可打印 ASCII；自定义时不发推测的 UA-CH。自动化标识保留，不保证网站免验证。新标签沿用窗口的同一配置。

助理控制的窗口在关联任务结束且无需等待用户输入时，由窗口监听器收尾。手动关闭和到期也会尝试保存当前标签截图。进程或控制管道意外断开时，已打开的窗口记为 `interrupted`，原因为 `browser_exited`。截图失败沿用最近画面并只记日志，临时存储失败在进程关闭后重试。历史卡片通过原 preview 端点读取持久截图。详见浏览器技术方案。

人工接管恢复普通公网导航。交还时，Sprout 关闭旧连接，从已批准地址重新发起 GET 并清理浏览器缓存，保留隔离资料中的登录 cookie。旧页面和控件引用随交接失效。

真实浏览器回归可通过 `SPROUT_TEST_CHROMIUM` 传入系统浏览器路径。测试只放行它创建的单个本机夹具。要另外验证公网 HTTPS，可通过 `SPROUT_TEST_CHROMIUM_PUBLIC_URL` 指定目标。当前用真实 Chrome 158 在 macOS 跑过固定公网 IP 和本机夹具。
