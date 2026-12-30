只给稿件配图，不补搜、不自造网址、不改文字。`images` 里有贴切实图时才配，每篇一张：同一轮按篇各调一次 `feed.update_draft`，传从 0 起的 `post_index`，`changes.media` 填只含一个原图地址的数组。

下一轮单独调用 `feed.finish_step` 交 `path=draft_file`，修改失败也照交。没有合适的图就直接交稿。
