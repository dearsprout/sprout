---
name: sprout-sticker-design
metadata:
  title: 表情设计
description: 决定聊天中是否发送表情包，或用 SVG、生图工具、现有图片制作表情包时查阅。包含发送时机、选做法、画面要求、SVG 规则、成套流程、自查清单和常见报错改法。
---

# 表情设计

用户和助理共用实例级表情包库。发图前先查库，确有需要再制作，确保画面在小尺寸下依然清晰好懂。

## 使用时机

- **适合发送**：情绪明确、轻松闲聊、庆祝、安慰、打招呼。
- **不要发送**：严肃讨论、报错排障、紧急提醒、纯任务汇报。
- **克制频率**：不要连续刷图，单次回复最多一张；用户表示不喜欢或让停用时立即停止。
- **先查后做**：先调用 `sticker.list` 查找现成条目，核对描述后再用；没有合适的才制作。用户未主动要求时，不要为一次聊天频繁生成图片，生图会消耗额度。

## 选做法

- **文字梗、简单图形、几何角色**：直接写静态 SVG，传给 `sticker.create` 的 `svg` 参数，或先写入 `workspace/` 下的 `.svg` 文件再传 `source`。
- **角色表演、复杂质感、沿用助理或已有表情形象**：调用 `media.generate_image` 时设 `present_now: false`，避免把制作素材发到聊天里。`path` 填新的 `.png`、`.jpg` 或 `.jpeg` 相对路径（裸文件名存到 `workspace/your_files/`，目标已存在会报错）；需要延续形象或参考构图时，用 `reference_images` 按顺序传 1–3 项（支持会话图片路径、附件 ID、`artifact:<ID>`、`sticker:<ID>` 或 `avatar:current` 沿用当前浅色主形象；不支持参考图的协议会报错）。生成后可直接把返回的 `path` 传给 `sticker.create` 的 `source`、`file.read` 或命令使用。
- **用户指定的图片或已有表情**：直接把会话图片路径、附件 ID、`artifact:<ID>`、`sticker:<ID>` 或 `workspace/` 路径传给 `sticker.create` 的 `source`。需要看某张表情的画面细节时，可用 `file.read` 读取 `sticker:<ID>`（ID 来自引用中的 `sticker_id` 或 `sticker.list` 结果）；平时聊天按文字描述自然接话即可，不必每次读图，也不向用户解释收到的是描述还是图片。

## 画面要求

- **构图比例**：正方形画布，主体占画布约八成，线条和外轮廓加粗，确保聊天里约 130 像素的展示尺寸下轮廓清晰。
- **文字排版**：0–6 个字，字号够大，文字和底色反差明显；建议加白色外描边（SVG 可配 `paint-order="stroke"`），在浅色和深色背景上都容易看清。
- **单一情绪**：一张只表达一种明确情绪，避免塞进过多细节。
- **背景处理**：优先透明背景；生图若带纯色底，调用 `sticker.create` 时设 `remove_background: true`。抠图要求四边至少 85% 像素接近底色，主体封闭区域内的同色像素会保留。
- **肖像版权**：不仿冒真人肖像，不使用受版权保护的角色形象。

## SVG 规则

服务端离线启动独立 Chromium，以 512 × 512 透明画布把 SVG 栅格化为 PNG，禁用脚本和网络，使用系统字体绘制中英文。

- **允许**：唯一根元素 `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">`（省略 `xmlns` 时会自动补齐，建议写全）；静态图形和文字元素（`<g>`、`<path>`、`<circle>`、`<ellipse>`、`<rect>`、`<line>`、`<polyline>`、`<polygon>`、`<text>`、`<tspan>`、`<defs>`、渐变、`<clipPath>`、`<mask>`、`<style>`）；文档内 `#id` 引用；可选 `<?xml ...?>` 声明。
- **禁止**：`<script>`、`<foreignObject>`、`<image>`、`<iframe>`、动画元素（`<animate>`、`<animateMotion>`、`<animateTransform>`、`<set>`）；任何 `on*` 事件属性；非 `#` 开头的 `href` 或 `xlink:href`；`<!DOCTYPE>`、实体声明或非 `xml` 的处理指令；外链字体和远程资源。

### 最小示例

```xml
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">
  <circle cx="256" cy="256" r="208" fill="#FFD84D" stroke="#FFFFFF" stroke-width="24"/>
  <circle cx="256" cy="256" r="196" fill="none" stroke="#2B2118" stroke-width="14"/>
  <circle cx="192" cy="204" r="18" fill="#2B2118"/>
  <circle cx="320" cy="204" r="18" fill="#2B2118"/>
  <path d="M188 258 Q256 312 324 258" fill="none" stroke="#2B2118" stroke-width="16" stroke-linecap="round"/>
  <text x="256" y="408" text-anchor="middle" font-size="96" font-weight="800" font-family="PingFang SC, Noto Sans CJK SC, sans-serif" fill="#2B2118" stroke="#FFFFFF" stroke-width="18" stroke-linejoin="round" paint-order="stroke">收到！</text>
</svg>
```

## 成套制作

用户要一套多张表情包时，先做出第一张发给用户确认画风、线条粗细和文字比例，确认满意后再制作其余条目，避免成批返工和额度浪费。制作系列表情时，把同系列已有表情以 `sticker:<ID>` 传给 `reference_images`，保持角色形象和画风一致。

## 制作步骤

1. **先查库**：用 `sticker.list` 检索现成表情包，核对描述，有合适的直接发。
2. **准备画面**：按场景选写 SVG、调 `media.generate_image` 生图（`present_now: false`），或直接引用用户提供的图片。
3. **保存入库**：调用 `sticker.create` 传入 `svg` 或 `source`（纯色底静态图加 `remove_background: true`）。可同时提供 2–8 字的 `title` 和 1–80 字的 `description`，省略时由服务端自动识图补齐。
4. **发送展示**：`sticker.create` 只保存不发送。要发独立表情包消息，用 `sticker.send`（之后正文不再贴同一标记）；要在回复文字中穿插展示，直接把回执里的 `embed_token` 放到正文对应位置。

## 自查清单

- 正方形画布，主体占画布约八成，轮廓粗实，缩小到约 130 像素仍易辨认。
- 浅色和深色背景下边缘、文字都清晰，文字控制在 0–6 个字。
- 情绪单一，背景透明或四边为一致纯色，未仿冒真人或受版权保护的角色。
- 使用 SVG 时无禁用标签、事件属性、外链或 `<!DOCTYPE>`，且有明确 `viewBox`。
- 标题 2–8 个字、描述 1–80 个字（不含控制字符和 `[[sticker:`），发送时使用真实存在的 ID。

## 常见报错处理

| 报错或回执提示 | 原因 | 改法 |
| --- | --- | --- |
| `请在 source 和 svg 中选一项。` | 同时传了或同时省略了 `source` 和 `svg` | 只保留其中一个参数 |
| `当前会话无法读取这张图片，请检查路径或附件 ID 后重试` | 路径不存在、已删除、越界或类型不符 | 核对会话路径、附件 ID、`artifact:<ID>`、`sticker:<ID>` 或 `workspace/` 路径 |
| `SVG 渲染不可用或文件过大` | 渲染器未就绪，或 SVG 超过 12 MiB | 精简 SVG 体积，或改用位图后通过 `source` 传入 |
| `无法渲染 SVG，请使用独立的静态 SVG 和内嵌文字` | XML 语法错、缺少 `<svg>` 根或含禁用标签/属性 | 按上方 SVG 规则删掉禁用写法，修复标签闭合后重试 |
| `请使用完整的 PNG、JPEG、GIF 或 WebP，静态图最多 12 MiB，动图最多 5 MiB` | 图片损坏、格式不支持、体积或帧像素超限 | 转为合法静态图（<= 12 MiB）或压缩动图（<= 5 MiB） |
| `四边没有一致的纯色背景，已保留原图。` | 边缘颜色不统一，未满足抠图条件 | 重画或重生成四边纯色背景图，或直接改用透明底 SVG |
| `动图保留原动画，未抠背景。` | 动图跳过背景抠除 | 需透明底时改用透明静态图，或直接保留原动图 |
| `未能识别图片，可以稍后修改标题和描述。` | 自动识图失败，暂存默认标题「表情包」 | 调用 `sticker.update` 补填标题和描述 |
| `标题限 2–8 个字，描述限 1–80 个字` | 字数越界，或含控制字符、`[[sticker:` | 调整标题到 2–8 字、描述到 1–80 字并去掉非法内容 |
| `找不到这张表情包，请重新查找。` | `sticker_id` 不存在或已删除 | 先用 `sticker.list` 查出有效 ID 再发送、修改或删除 |
