search 搜索音乐。必填 type（song、playlist、artist 或 album）、query（单行不超过 180 字，不以 - 开头，不含私人资料）；可选 limit（整数 1–20，默认 10）、offset（非负整数，用返回的 nextOffset 翻页）。播放时只给返回的网易云链接让用户点开，不说“已经在播放”；遵守平台内容限制。
daily 查每日推荐。无必填项；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。播放时给返回的链接让用户点开，不说“已经在播放”。
liked 查喜欢的歌。无必填项；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。
playlists 查我的歌单。无必填项；可选 type（created 或 collected，默认 created）、limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。
playlist 查歌单曲目。必填 playlistId（搜索或列表返回的标识，不用播放网址中的数字）；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。
recent 查最近播放。无必填项；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。
lyrics 查歌词。必填 songId（搜索或列表返回的 32 位标识，不用播放网址中的数字）。遵守版权和平台展示限制。
like 收藏歌曲。必填 songId（搜索或列表返回的 32 位标识）。以工具成功回执为准，结果未知时不自动重做。
unlike 取消收藏歌曲。必填 songId（搜索或列表返回的 32 位标识）。需用户确认，以回执为准。
create_playlist 新建歌单。必填 name（1–40 字单行，不以 - 开头，不含私人资料）。以工具成功回执为准，结果未知时不自动重做。
add_song 向歌单加歌。必填 playlistId、songId（均用搜索或列表返回的标识）。以工具成功回执为准，结果未知时不自动重做。
remove_song 从歌单移除歌曲。必填 playlistId、songId（均用搜索或列表返回的标识）。需用户确认，以回执为准。
delete_playlist 删除歌单。必填 playlistId（搜索或列表返回的标识）。需用户确认；若平台未开放此命令则停止并告知用户。