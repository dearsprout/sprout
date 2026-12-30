search 搜电子书。必填 query（单行不超过 180 字，只填书名、作者或关键词，不带会话或私人内容）；可选 limit（整数 1–20）、offset（非负整数，用返回的 nextOffset 翻页）。结果优先附 readerLink，其次 deepLink，无链接不编造。
book 查书籍信息。必填 bookId（搜索或列表返回的字符串）。附返回的 readerLink 或 deepLink，缺失字段不当作 0。
chapters 查章节目录。必填 bookId；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。
shelf 查书架。无必填项；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。total 含专辑和文章收藏入口，附返回的 readerLink 或 deepLink。
progress 查阅读进度。必填 bookId。progress 为百分数，1 表示 1%，100 才是读完；缺失字段不当作 0。
reading_detail 查单书逐日阅读记录。必填 bookId；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。时长单位为秒，日期为秒级时间戳；明细缺失不当作 0 或未读。
stats 查阅读统计。无必填项；可选 mode（weekly、monthly、annually、overall）、baseTime（周期内秒级时间戳，非负整数）。totalReadTime 为总秒数；缺失字段不当作 0。
notebooks 查笔记本。无必填项；可选 limit（整数 1–20）、lastSort（非负整数，用返回的 nextLastSort 翻页）。笔记数按划线加想法加书签计算，缺失字段不当作 0。
highlights 查我的划线。必填 bookId；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。统计笔记数按划线加想法加书签计算，缺失字段不当作 0。
thoughts 查我的想法。必填 bookId；可选 limit（整数 1–20）、synckey（非负整数，hasMore 为 1 时沿用返回的 synckey 翻页）。缺失字段不当作 0。
popular_highlights 查热门划线。必填 bookId；可选 chapterUid（非负整数）、limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。
reviews 查公开点评。必填 bookId；可选 reviewListType（0 全部、1 推荐、2 不行、3 最新、4 一般）、limit（整数 1–20）、offset（整数 0–99，用 nextOffset 翻页，最多 100 条）、synckey（非负整数）。
recommend 个性化推荐。无必填项；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。不传额外 context，仅按本次推荐需求请求、不带会话或私人内容；附返回的 readerLink 或 deepLink。
similar 查相似书。必填 bookId；可选 limit（整数 1–20，默认 12）、offset（非负整数，用 nextOffset 翻页）、sessionId（单行不超过 160 字，翻页沿用返回的 sessionId）。不传额外 context，仅按本次需求请求、不带会话或私人内容；附返回的 readerLink 或 deepLink。
friends 查朋友在读。无必填项；可选 limit（整数 1–20）、offset（非负整数，用 nextOffset 翻页）。只展示可见朋友，缺失字段不当作 0。