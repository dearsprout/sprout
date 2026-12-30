search 必填 query。可选 limit（整数 1–10，不加引号）。搜索知乎问题、回答或文章。
hot_list 可选 limit（整数 1–30，默认 30，不加引号）。获取知乎热榜。示例 {"limit":10}。
question_answers 必填 questionUrl（完整知乎问题网址）。可选 offset（非负整数）、limit（整数 1–50，默认 20，一般省略）。用返回的 nextOffset 翻页。
collections 可选 limit（整数 1–50，默认 20，一般省略）。查看最近的收藏。
favlists 可选 limit（整数 1–50，默认 20，一般省略）。列出收藏夹，返回 favlistUrlToken。
favlist_contents 必填 favlistUrlToken（由 favlists 返回的整数，不加引号）。可选 offset（非负整数）、limit（整数 1–50，默认 20，一般省略）。用返回的 nextOffset 翻页。
followees 查看关注的人。可选 offset（非负整数）、limit（整数 1–50，默认 20，一般省略，首传 {}）。按返回的 nextOffset 翻页，不按条数推算。若知乎拒绝指定数量，省略 limit 重试。