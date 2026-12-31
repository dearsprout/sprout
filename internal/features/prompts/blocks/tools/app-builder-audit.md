立项后、交付前、修改源码后或审查需复跑时调用 `app_builder.audit`。默认传 `{}`；当主要内容需要交互或录入后才出现时，按类型传且仅传一种测试样本（不可混传）：
- 动态应用传 `sample_state`（JSON 对象，临时代替初始状态）。
- 静态应用传 `sample_script`（非空经典脚本字符串，在隔离文档首绘后执行一次）。

样本仅在本次审计生效，用于跑通关键只读查询或模拟静态输入，绝不写回正式初始文件，也不要只审初始空页或把样本状态当成正式数据。

审计始终保留 `390×844`、`1280×800` 各明暗 `data-theme` 四张初始画面，传样本时额外附两张手机画面，不能忽略缺图。先解决解析、运行、插图展开、查询和布局等程序错误；程序未过时会跳过后续并行复核。结合实际画面判断对比度和 `small_targets` 等提示；`visual` 是文字形式的设计建议，不能当成安全通过。内容只审一次。reviews.content 为 passed、advisory、unavailable 或 waived。P0 由你核实，确认后集中修复一次；其他建议不单独返工。内容不可用时自行核实并说明。程序和安全检查仍需通过，reviews.security 为 passed、improve、rejected 或 incomplete。首次、续做和再次提交均可按需用 reconsideration.content 和 reconsideration.security 提供对应依据，每项最多 800 字。已完成的内容审查不重复调用。
