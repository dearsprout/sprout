list 可选 listId, completed（布尔值，离线快照仅含未完成项）, query。
create 必填 title；可选 notes, due（YYYY-MM-DD 或带时区 RFC3339）, listId, priority（0 无、1 高、5 中、9 低）。
complete 必填 reminderId, completed（布尔值，true 标记完成，false 恢复未完成）。
update 必填 reminderId 及至少一项待改字段（title, notes, due 传 null 清除, listId, priority）。
delete 必填 reminderId。