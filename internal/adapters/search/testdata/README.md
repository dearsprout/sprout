# 离线样本

各驱动只保留首条记录中解析所需的字段，长摘要截短。测试用注入的传输函数回放。以下五项来自本次公开 GET 请求。

- [hn](https://hn.algolia.com/api/v1/search?query=golang&tags=story&hitsPerPage=1)
- [arxiv](https://export.arxiv.org/api/query?max_results=1&search_query=all%3Aquantum)
- [wikipedia](https://en.wikipedia.org/w/api.php?action=query&format=json&list=search&srlimit=1&srsearch=Go%20programming%20language)
- [github](https://api.github.com/search/repositories?per_page=1&q=golang)
- [rss](https://feeds.bbci.co.uk/news/world/rss.xml)

GDELT 的实时请求返回 HTTP 429。正常条目取自 [Tbilisi Data Atlas 归档](https://antopolskiy.github.io/tbilisi-data-atlas/sources/gdelt-doc-tbilisi-news/)，还原到 DOC 的 articles 数组。SearXNG 取自 [Webshift 公开问题中的响应](https://github.com/x-hannibal/webshift/issues/1)。

带密钥接口使用各自公开文档的响应节选，没有调用付费接口。来源为 [百度千帆](https://cloud.baidu.com/doc/qianfan-api/s/Jmwbl4qxs)、[Tavily](https://docs.tavily.com/documentation/api-reference/endpoint/search) 和 [Perplexity](https://docs.perplexity.ai/api-reference/search-post)。
