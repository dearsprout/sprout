search 必填 query；可选 near（{text} 或 {latitude,longitude}，默认当前位置）, radiusMeters（1–200000）, limit（1–50）。回复地点时附上返回的 mapsUrl。
directions 必填 to, mode（drive|walk|transit）；可选 from（默认当前位置）, departAt 或 arriveAt（二选一，带时区 RFC3339）；地点传 {text} 或 {latitude,longitude}。回复路线时附上返回的 mapsUrl。
current_location 传空对象 {}；仅在需要实时位置时调用。