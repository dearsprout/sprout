# 静态应用规则

待审源码为单文件 `index.html`。宿主程序检查已排除外部脚本和 `<script type="module">`。按内容审查的严重度标准核查以下各项，保留宿主强制约束。

- `mode` 为 `new` 时，不得照搬 `static-base` 黄色行李牌示例风格。
- 不得使用 `localStorage`、`sessionStorage`、`IndexedDB`、`document.cookie`（编辑旧应用且未要求迁移时，旧版遗留除外）。
- 不得伪造持久化保存。
