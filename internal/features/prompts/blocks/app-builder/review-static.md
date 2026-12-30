# 静态应用规则

待审源码为单文件 `index.html`。宿主程序检查已排除外部脚本和 `<script type="module">`。以下任一项不满足，记 `[必须修复]`：

- `mode` 为 `new` 时，不得照搬 `static-base` 黄色行李牌示例风格。
- 不得使用 `localStorage`、`sessionStorage`、`IndexedDB`、`document.cookie`（编辑旧应用且未要求迁移时，旧版遗留除外）。
- 不得伪造持久化保存。
