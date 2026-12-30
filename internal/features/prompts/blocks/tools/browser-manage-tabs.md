`browser.manage_tabs` 用于已绑定云窗口的浏览岗位管理当前窗口内的标签，不可跨窗口操作。

续用已有窗口时先用 `list` 获取真实标签 `id` 和 `active` 状态。`select` 和 `close` 须指定当前窗口内的 `tab`；切换或新开标签后会重新核对站点授权，必须丢弃旧页的所有元素 `ref`，并以新的观察结果为准。

`open` 有两种互斥方式：传入 HTTP(S) `url`，或传入源 `tab` 加上本任务已成功观察到的链接 `ref`（须能对应观测到的 `href`）；都不传时打开 `about:blank`。

不要关闭窗口里的最后一个标签；需要关闭整个窗口时改用 `browser.manage_windows`。
