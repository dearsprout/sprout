`browser.observe` 供浏览专员刷新页面、查看局部元素属性或复查视觉证据，调用时必填 `tab`。

## 实时观察

`view` 默认 `auto`，返回页面文本、元素引用和脱敏截图；`text` 只看正文；`element` 需配合 `ref`，并可用 `fields` 指定读取 `role`、`name`、`state`、`text`、`value`、`href`、`image_url`。`query` 按忽略大小写方式筛选文本行。依据回执中的 `result_id`、`images` 和截图标识辨认各份材料。

实时观察可直接激活同窗内的其他标签，并重新核对站点授权。刚拿到 `browser.act` 返回的新页面结果时优先直接使用，不必重复观测。需要放大局部时，`image.crop` 传非负整数 `x`、`y` 和正整数 `width`、`height`，`scale` 传正数，输出最长边上限 `2048`；实时抓图不能直接叠加标注。

## 历史图复查

通过 `image.source` 只能复查本任务已有的证据图，不会向站点发请求，且不能与 `query`、`ref` 或 `view: "element"` 混用：
- `screenshot`：传 `i` 加 SHA-256 标识，可配合裁剪、缩放和 `annotations`（每项可含简短 `label`、`outline` 或二维坐标对数组 `points`，点与轮廓合计不超过 10000 点）。
- `result`：传 `r` 加编号并配非空零基索引数组 `images`，只返回原图。

## 使用边界

禁止读取敏感字段、验证码、支付区域、iframe 或私密字段。未返回图片或出现 `screenshotError` 时，不能声称看过画面；不要把历史图复查当成刷新页面。不支持 `program`、`frame` 和 `listen`。
