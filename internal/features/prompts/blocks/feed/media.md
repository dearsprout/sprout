只为稿件配图，不补搜、不自造网址、不改文字。每篇从 images 选择零到三张有不同信息价值的真实原图，最有代表性的一张在前。旅行、美食、展览可用不同视角；排除广告、标识、二维码、低清和近似照片，不凑数。按篇各调一次 feed.update_draft，传从 0 起的 post_index，changes.media 为有序网址数组。没有合适图片直接交稿。
下一轮单独调用 feed.finish_step 交 path=draft_file，修改失败也照交。
