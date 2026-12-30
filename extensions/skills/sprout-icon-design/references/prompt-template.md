# 生图提示词模板

供 `sprout-icon-design` 技能在生成 Sprout 自有 3D 实物图标时直接套用。英文模板对主流生图模型表现更稳定，同一批次保持正文逐字不变，只替换 `{subject}`（成对物体、字符主体和黑八球例外按对应小节改写）。

## 模板选择

- **模板 A（透明背景直出，`v2-transparent`）**：生图工具或模型支持原生透明通道输出时优先使用。省去抠图步骤、减少边缘色晕，出图后直接进入居中缩放和量化导出。
- **模板 B（纯色背景后去背，`v2-solid`）**：生图工具不支持透明背景输出时使用。画面铺满统一中性灰背景，出图后再执行去背。
- 同一批次固定使用其中一份模板，并在素材记录中注明 `v2-transparent` 或 `v2-solid`，不在同批混用。

## 模板 A：透明背景直出

> 模板版本：`v2-transparent`

```text
A single {subject}, rendered as a refined 3D miniature physical object with a tactile sculptural feel. Strict straight-on eye-level front view with a horizontal camera at center height, upright and level, no top-down or elevated tilt, showing zero or barely any top surface, centered in a square frame with generous empty margin on all four sides. Built from simple geometric forms with a clear, compact silhouette and minimal surface detail so the icon stays immediately recognizable when scaled down to 32 to 40 pixels. Soft, even lighting from the upper left with a subtle soft contact shadow directly beneath. Colored with one or two bright, theme-appropriate colors paired with light neutral tones; no black or very dark surfaces on the main body so the icon remains visible on dark backgrounds. Subtle finishes of matte resin, anodized metal, or smooth paper; refined and restrained, never cartoonish or childish; avoid transparent or glass parts unless essential. No text, letters, numbers, logos, watermarks, or human figures. Isolated object, transparent background, no floor or backdrop, no vignette or extra props.
```

中文要点：严格正面平视（相机水平居中、看不到顶面或仅露极少顶面）居中的单个精致 3D 实物小雕塑，简洁几何轮廓、左上柔光配底部贴地轻阴影、1–2 种亮色搭浅中性色（主体无黑色）、哑光树脂/阳极氧化金属/纸类质感、无文字标志人物、孤立透明背景且无地板和背景布。

## 模板 B：纯色背景后去背

> 模板版本：`v2-solid`

```text
A single {subject}, rendered as a refined 3D miniature physical object with a tactile sculptural feel. Strict straight-on eye-level front view with a horizontal camera at center height, upright and level, no top-down or elevated tilt, showing zero or barely any top surface, centered in a square frame with generous empty margin on all four sides. Built from simple geometric forms with a clear, compact silhouette and minimal surface detail so the icon stays immediately recognizable when scaled down to 32 to 40 pixels. Soft, even lighting from the upper left with a subtle soft contact shadow directly beneath. Colored with one or two bright, theme-appropriate colors paired with light neutral tones; no black or very dark surfaces on the main body so the icon remains visible on dark backgrounds. Subtle finishes of matte resin, anodized metal, or smooth paper; refined and restrained, never cartoonish or childish; avoid transparent or glass parts unless essential. No text, letters, numbers, logos, watermarks, or human figures. Set against a completely flat, solid uniform neutral gray background filling the entire frame, with no gradients, floor line, vignette, or extra props.
```

中文要点：主体视觉规范与模板 A 完全一致，末尾改为铺满画面的平坦纯中性灰背景（无渐变、无地平线、无暗角和多余道具），供后续统一去背。

## 主体变量填法

模板开头已有 `A single`，`{subject}` 只填简短英文名词短语（通常 2–5 词），**不带 `a`、`an`、`the`**：

- 可带 1 个说明基本形态的词（如 `open`、`closed`、`folded`、`compact`、`standing`），帮助固定轮廓。
- 不填情绪词、风格词、比喻说法、颜色、灯光、背景或材质词，这些全部由固定模板控制。
- 优先选体块厚实的日常实物，避开细长物件和自带文字或数字的物件。

| 合格 `{subject}` | 拼入模板后的开头 | 不合格写法 | 问题说明 |
| --- | --- | --- | --- |
| `open hardcover book` | `A single open hardcover book, ...` | `an open hardcover book` | 带不定冠词，与 `A single` 重复 |
| `wide coffee mug` | `A single wide coffee mug, ...` | `the coffee mug` | 带定冠词，与 `A single` 重复 |
| `compact dumbbell` | `A single compact dumbbell, ...` | `matte black steel dumbbell` | 夹带材质词和禁止的黑色 |
| `travel suitcase` | `A single travel suitcase, ...` | `rising rocket symbolizing growth` | 使用视觉比喻，偏离实物用途 |
| `piggy bank` | `A single piggy bank, ...` | `clear glass piggy bank full of coins` | 引入透明材质和过多细碎细节 |
| `standing desk calendar` | `A single standing desk calendar, ...` | `desk calendar printed with 2026` | 诱导画面出现数字和文字 |
| `potted succulent` | `A single potted succulent, ...` | `thin dry twig` | 轮廓过细，缩到 32–40 像素难辨认 |

## 成对或组合物体写法

当主体天然由两件或一组独立物件构成时，不要把复数或两个物件直接塞入 `A single {subject}`，否则模型容易将它们融合成单个连体造型。

改写规则：将模板第一句的

```text
A single {subject}, rendered as a refined 3D miniature physical object with a tactile sculptural feel.
```

替换为以下两种固定开头之一（使用模板 A 时，末尾 `Isolated object` 同步改为 `Isolated objects`；其余句子保持逐字不变）：

- **成对物件**：
  `A pair of {subject}, placed neatly side by side as two distinct pieces, rendered as refined 3D miniature physical objects with a tactile sculptural feel.`
- **组合物件**：
  `A set of {subject}, arranged neatly together as distinct pieces, rendered as refined 3D miniature physical objects with a tactile sculptural feel.`

示例（`{subject}` 同样不带冠词）：

| 条目 | 改写后的第一句 |
| --- | --- |
| 悲喜双面具（`performing_arts`） | `A pair of comedy and tragedy theater masks, placed neatly side by side as two distinct pieces, rendered as refined 3D miniature physical objects with a tactile sculptural feel.` |
| 一对骰子（`game_die`） | `A pair of rounded game dice, placed neatly side by side as two distinct pieces, rendered as refined 3D miniature physical objects with a tactile sculptural feel.` |
| 刀叉（`fork_and_knife`） | `A set of dining fork and table knife, arranged neatly together as distinct pieces, rendered as refined 3D miniature physical objects with a tactile sculptural feel.` |
| 保龄球与球瓶（`bowling`） | `A set of bowling ball and two bowling pins, arranged neatly together as distinct pieces, rendered as refined 3D miniature physical objects with a tactile sculptural feel.` |

## 字符主体例外

现有目录的数字键帽、字母按钮等条目以字符为主体。保留指定字符，去掉其他文字。

套用模板时，仅将

```text
No text, letters, numbers, logos, watermarks, or human figures.
```

改为：

```text
No extra text, logos, watermarks, or human figures.
```

并将 `{subject}` 明确写成圆角立体键帽块或浮雕字符块，例如：

- `keycap_1`：`rounded square keycap tile embossed with the bold number 1`
- `a_button_blood_type`：`rounded square badge embossed with the bold letter A`
- `sos_button`：`rounded square emergency tile embossed with the bold letters SOS`

## 黑八球

仅 `pool_8_ball` 使用本例外。主体填 `pool eight ball`。用下列说明替换模板的配色和材质句，文字限制使用字符主体例外的句式。

```text
Black spherical body with a soft cool gray rim highlight for dark backgrounds. A large white circular inlay centered on the front face bears exactly one upright, bold, black sans-serif numeral "8", with two distinct open counters. Subtle matte resin finish, refined and restrained, never cartoonish or childish.
```

## 使用规则

- 同批生成保持选定模板（A 或 B）正文一致，只替换 `{subject}`；仅在成对/组合物体、字符主体或黑八球例外时按本页固定句式改写对应句。
- 单张结果出现俯视过重、双件粘连或轮廓不清时，先沿用原模板重生；同一 `{subject}` 连续两次不理想，只把 `{subject}` 换为更紧凑的同类实物，不临时改动模板正文。
- 如需调整整体视觉方向，在开启新批次前修订模板、递增版本号并重新出样图确认。
