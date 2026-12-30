list_events 必填 start, end（同用 YYYY-MM-DD 或同用带时区 RFC3339，跨度最多 366 天）；可选 query。
create_event 必填 title, start, end, allDay（全天用 YYYY-MM-DD 含最后一天，非全天用带时区 RFC3339）；可选 location, notes, url, calendarId, alertMinutes:[整数], recurrence:{frequency:daily|weekly|monthly|yearly,interval?,weekdays?:[1..7，周一为1],until?:YYYY-MM-DD 或 count?}。缺少次要信息时采用合理默认（如没说时长按 1 小时）并在回复里说明；仅在日期含糊到会选错天时询问。
update_event 必填 eventId, span（this|future）及至少一项待改字段（title, start, end, allDay, location, notes, url, calendarId, alertMinutes）；重复日程传 occurrenceStart。
delete_event 必填 eventId, span（this|future）；重复日程传 occurrenceStart。