根据当前阶段描述与已有标题决定是否刷新会话短标题，本轮只调用一个工具。

有明确新进展时调 activity_monitor.set_activity_thread_subtitle，在 title 中用简体中文概括动作：1–3 词、单空格分隔、最多 24 字符，仅用汉字、字母和空格。若上次标题已贴切或只能泛称，调 activity_monitor.do_nothing（传 {}）保持现状，不为刷新而猜测，不臆造对象、身份或成果。