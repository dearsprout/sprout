package services

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

var readerPaths = map[string]string{
	"search": "/store/search", "book": "/book/info", "chapters": "/book/chapterinfo", "progress": "/book/getprogress", "reading_detail": "/book/readinfo", "shelf": "/shelf/sync", "stats": "/readdata/detail", "notebooks": "/user/notebooks", "highlights": "/book/bookmarklist", "thoughts": "/review/list/mine", "popular_highlights": "/book/bestbookmarks", "reviews": "/review/list", "recommend": "/book/recommend", "similar": "/book/similar", "friends": "/discover/interact/type3",
}

func (p *Client) reader(ctx context.Context, secret, path string, args map[string]any) (map[string]any, error) {
	args["api_name"] = path
	args["skill_version"] = "1.0.7"
	raw, err := p.request(ctx, "POST", "https://i.weread.qq.com/api/agent/gateway", nil, args, secret)
	if err != nil {
		return nil, err
	}
	data, err := protectedObject(raw, secret)
	if err != nil {
		return nil, err
	}
	if code, ok := data["errcode"]; ok && fmt.Sprint(code) != "0" {
		msg, _ := data["errmsg"].(string)
		if strings.Contains(strings.ToLower(msg), "key") || strings.Contains(msg, "授权") || strings.Contains(msg, "登录") || fmt.Sprint(code) == "401" {
			return nil, cc.ErrCredentialRejected
		}
		return nil, fmt.Errorf("%w: 微信读书未接受查询，请核对书籍标识和翻页参数", cc.ErrInvalidInvocation)
	}
	return data, nil
}
func (p *Client) VerifyReader(ctx context.Context, secret string) error {
	if !strings.HasPrefix(secret, "wrk-") || len(secret) <= 4 {
		return cc.ErrCredentialRejected
	}
	data, e := p.reader(ctx, secret, "/user", map[string]any{})
	if e != nil {
		return e
	}
	if data["userVid"] == nil && data["name"] == nil {
		return cc.ErrProviderUnreachable
	}
	return nil
}
func (p *Client) ReadBooks(ctx context.Context, in Command, secret string) (json.RawMessage, error) {
	args, err := protectedObject(in.Arguments, secret)
	if err != nil {
		return nil, err
	}
	limit, offset := number(args, "limit"), number(args, "offset")
	delete(args, "limit")
	delete(args, "offset")
	switch in.Command {
	case "search":
		args["keyword"] = args["query"]
		args["context"] = "查书：" + args["query"].(string)
		args["scope"] = 10
		delete(args, "query")
	case "recommend":
		args["context"] = "推荐我可能喜欢的书"
	case "similar":
		args["context"] = "找这本书的相似书"
		args["maxIdx"] = offset
		if limit == 0 {
			limit = 12
		}
	case "thoughts":
		args["bookid"] = args["bookId"]
		delete(args, "bookId")
	case "reviews":
		if limit == 0 {
			limit = 20
		}
		limit = min(limit, 100-offset)
	}
	switch in.Command {
	case "search", "recommend", "friends", "reviews", "similar":
		if offset > 0 {
			args["maxIdx"] = offset
		}
		if limit > 0 {
			args["count"] = limit
		}
	case "notebooks", "thoughts":
		if limit > 0 {
			args["count"] = limit
		}
	}
	data, e := p.reader(ctx, secret, readerPaths[in.Command], args)
	if e != nil {
		return nil, e
	}
	if limit == 0 {
		limit = 20
	}
	switch in.Command {
	case "shelf":
		books, _ := data["books"].([]any)
		albums, _ := data["albums"].([]any)
		mp, _ := data["mp"].(map[string]any)
		data["total"] = len(books) + len(albums)
		if len(mp) > 0 {
			data["total"] = len(books) + len(albums) + 1
			data["hasArticleCollection"] = true
		}
		data["items"] = append(books, albums...)
		delete(data, "books")
		delete(data, "albums")
		pageReader(data, "items", offset, limit)
	case "reading_detail":
		if d, ok := data["readDetail"].(map[string]any); ok {
			pageReader(d, "data", offset, limit)
		}
	case "chapters":
		pageReader(data, "chapters", offset, limit)
	case "highlights":
		pageReader(data, "updated", offset, limit)
		delete(data, "chapters")
	case "popular_highlights":
		pageReader(data, "items", offset, limit)
	case "search", "recommend", "similar", "reviews", "notebooks":
		key, cursor, next := "books", "searchIdx", "nextOffset"
		switch in.Command {
		case "search":
			groups, _ := data["results"].([]any)
			if len(groups) > 0 {
				g, _ := groups[0].(map[string]any)
				data["books"] = g["books"]
			}
			delete(data, "results")
		case "similar":
			if d, ok := data["booksimilar"].(map[string]any); ok {
				data = d
			}
			cursor = "idx"
		case "reviews":
			key, cursor = "reviews", "idx"
			data["hasMore"] = data["reviewsHasMore"]
		case "notebooks":
			cursor, next = "sort", "nextLastSort"
		}
		rows, _ := data[key].([]any)
		if len(rows) > 0 && fmt.Sprint(data["hasMore"]) != "0" {
			last, _ := rows[len(rows)-1].(map[string]any)
			if last[cursor] != nil && (in.Command != "reviews" || number(last, cursor) < 100) {
				data[next] = last[cursor]
			}
		}
	case "friends":
		if number(data, "hasMore") == 1 {
			data["nextOffset"] = data["nextMaxIdx"]
		}
	}
	out := projectReader(data, 0)
	raw, e := json.Marshal(out)
	if e != nil || len(raw) > 128<<10 {
		return nil, cc.ErrResponseWithheld
	}
	return raw, nil
}
func pageReader(obj map[string]any, key string, offset, limit int) {
	rows, ok := obj[key].([]any)
	if !ok {
		return
	}
	end := min(offset+limit, len(rows))
	obj[key] = rows[min(end, offset):end]
	if end < len(rows) {
		obj["nextOffset"] = end
	}
}

const readerScalars = "bookId title author name authorName category intro publisher isbn wordCount newRating newRatingCount reason chapterIdx chapterUid chapterName level progress recordReadingTime updateTime readUpdateTime finishTime finishReading readingBookDate readingProgress readingTime finishedDate showDetail totalReadingTime totalReadDay continueReadDays beginReadingDate lastReadingDate longestReadingDate longestReadingTime avgReadingTime readDate readTime noteCount reviewCount underlineCount markCount bookmarkCount totalBookCount totalNoteCount totalCount hasMore synckey nextOffset nextLastSort total hasArticleCollection albumId markedStatus markText createTime content abstract star isFinish reviewsCnt sessionId baseTime readDays totalReadTime dayAverageReadTime compare stat counts categoryTitle preferCategoryWord preferTimeWord hadReadingCount finishReadingCount wrReadTime wrListenTime"

func projectReader(v any, depth int) any {
	if depth > 8 {
		return nil
	}
	switch obj := v.(type) {
	case map[string]any:
		out := map[string]any{}
		copyValues(out, obj, readerScalars)
		for _, k := range []string{"readerLink", "deepLink"} {
			link, _ := obj[k].(string)
			u, e := url.Parse(link)
			if e == nil && len(link) <= 2048 && u.User == nil && ((u.Scheme == "https" && (u.Host == "weread.qq.com" || strings.HasSuffix(u.Host, ".weread.qq.com"))) || u.Scheme == "weread") {
				out[k] = link
			}
		}
		for _, k := range strings.Fields("books book bookInfo albumInfo items chapters readDetail data updated reviews review users readStat shareInfo readLongest preferCategory preferAuthor") {
			if val := obj[k]; val != nil {
				out[k] = projectReader(val, depth+1)
			}
		}
		return out
	case []any:
		items := []any{}
		for _, row := range obj[:min(len(obj), 20)] {
			items = append(items, projectReader(row, depth+1))
		}
		return items
	case string:
		return guard.ShortText(120, obj)
	}
	return nil
}
