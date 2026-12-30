package connector

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestOperationExamples(t *testing.T) {
	cases := []struct{ op, accept, reject, reason string }{
		{"calendar.create_event", `{"title":"会","start":"2026-01-01","end":"2026-01-02","allDay":true}`, `{"title":"会","start":"2026-01-01","end":"2026-01-02","allDay":true,"alertMinutes":[-1]}`, `calendar.create_event 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"calendar.delete_event", `{"eventId":"e","span":"future"}`, `{"eventId":"e","span":"all"}`, `calendar.delete_event 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"calendar.list_events", `{"start":"2026-01-01","end":"2026-01-02"}`, `{"start":"2026-01-02","end":"2026-01-01"}`, `calendar.list_events 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"calendar.update_event", `{"eventId":"e","span":"this","title":"会"}`, `{"eventId":"e","span":"this"}`, `calendar.update_event 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"ctrip.query", `{"query":"杭州"}`, `{"query":"支付"}`, `query 只写本次出行的地点、日期和必要条件，最多 180 字，不含个人身份、联系方式、订单或交易请求`},
		{"kuaidi100.auto_number", `{"kuaidiNum":"ABC-123"}`, `{"kuaidiNum":"1"}`, `kuaidiNum 填快递单号字符串，查询轨迹时顺丰、顺丰快运和中通需要收件或寄件人的 11 位手机号 phone`},
		{"kuaidi100.estimate_price", `{"kuaidicom":"jd","recAddr":"杭州","sendAddr":"上海","weight":1}`, `{"kuaidicom":"jd","recAddr":"杭州","sendAddr":"上海","weight":0}`, `kuaidicom 仅支持 shunfeng jd debangkuaidi yuantong zhongtong shentong yunda ems，recAddr 和 sendAddr 填收寄地区，weight 填公斤数`},
		{"kuaidi100.estimate_time", `{"from":"杭州","to":"上海","expType":"普通","kuaidicom":"jd"}`, `{"from":"杭州","to":"上海","expType":"普通","kuaidicom":"jd","orderTime":"1"}`, `orderTime 格式为 YYYY-MM-DD HH:mm:ss`},
		{"kuaidi100.estimate_time_with_logistic", `{"from":"杭州","to":"上海","expType":"普通","kuaidicom":"jd","logistic":[{"time":"2026-01-01 01:00:00","context":"上海","status":"在途"}]}`, `{"from":"杭州","to":"上海","expType":"普通","kuaidicom":"jd","logistic":[]}`, `logistic 传 1–20 条轨迹，不超过 4096 字节`},
		{"kuaidi100.query_trace", `{"kuaidiNum":"ABC-123"}`, `{"kuaidiNum":"1"}`, `kuaidiNum 填快递单号字符串，查询轨迹时顺丰、顺丰快运和中通需要收件或寄件人的 11 位手机号 phone`},
		{"mail.folders", `{}`, `{"extra":true}`, `mail.folders 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"mail.list", `{"folder":"已发送","starred":true,"unread":false,"limit":20,"offset":1}`, `{"starred":"true"}`, `mail.list 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"mail.search", `{"query":"树","from":"李","to":"张","subject":"信","startDate":"2026-01-01","endDate":"2026-01-01"}`, `{"startDate":"2026-02-29"}`, `mail.search 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"mail.read", `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","offset":10}`, `{"messageId":"1"}`, mailIDHelp},
		{"mail.download_attachment", `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","index":1}`, `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","index":0}`, `请按 read 返回的 messageId 和附件序号 index（从 1 开始）下载`},
		{"mail.send", `{"to":["a@example.org"],"subject":"草稿","body":"文字","attachments":["file"]}`, `{"to":["abc"],"subject":"草稿","body":"文字"}`, `收件人仅填完整邮箱地址，不含姓名或换行`},
		{"mail.forward", `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","to":["a@example.org"]}`, `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789"}`, `mail.forward 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"mail.create_draft", `{"subject":"文字"}`, `{}`, `请至少提供一个要保存的草稿字段`},
		{"mail.update_draft", `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","cc":[],"attachments":[]}`, `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789"}`, `请至少提供一个要保存的草稿字段`},
		{"mail.reply", `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","body":"文字"}`, `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","to":["a@example.org"],"body":"文字"}`, `mail.reply 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"mail.reply_all", `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","body":"文字"}`, `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789","to":["a@example.org"],"body":"文字"}`, `mail.reply_all 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"mail.delete_draft", `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789"}`, `{"messageId":"1"}`, mailIDHelp},
		{"mail.send_draft", `{"messageId":"m_abcdefghijklmnopqrstuvwxy0123456789"}`, `{"messageId":"1"}`, mailIDHelp},
		{"mail.mark_read", `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789"]}`, `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789","m_abcdefghijklmnopqrstuvwxy0123456789"]}`, mailBatchHelp},
		{"mail.mark_unread", `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789"]}`, `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789","m_abcdefghijklmnopqrstuvwxy0123456789"]}`, mailBatchHelp},
		{"mail.star", `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789"]}`, `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789","m_abcdefghijklmnopqrstuvwxy0123456789"]}`, mailBatchHelp},
		{"mail.unstar", `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789"]}`, `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789","m_abcdefghijklmnopqrstuvwxy0123456789"]}`, mailBatchHelp},
		{"mail.move", `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789"],"destination":"归档"}`, `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789","m_abcdefghijklmnopqrstuvwxy0123456789"]}`, mailBatchHelp},
		{"mail.copy", `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789"],"destination":"归档"}`, `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789","m_abcdefghijklmnopqrstuvwxy0123456789"]}`, mailBatchHelp},
		{"mail.archive", `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789"]}`, `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789","m_abcdefghijklmnopqrstuvwxy0123456789"]}`, mailBatchHelp},
		{"mail.trash", `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789"]}`, `{"messageIds":["m_abcdefghijklmnopqrstuvwxy0123456789","m_abcdefghijklmnopqrstuvwxy0123456789"]}`, mailBatchHelp},
		{"maps.current_location", `{}`, `{"query":"x"}`, `maps.current_location 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"maps.directions", `{"mode":"walk","to":{"text":"车站"}}`, `{"mode":"bike","to":{"text":"车站"}}`, `maps.directions 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"maps.search", `{"query":"车站","limit":50}`, `{"query":"车站","limit":51}`, `limit 须为 1–20 的整数，offset 须为非负整数，按返回的 nextOffset 翻页`},
		{"netease_music.add_song", `{"songId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","playlistId":"123"}`, `{}`, `请使用搜索或列表返回的标识 songId playlistId，不要使用播放网址中的数字`},
		{"netease_music.create_playlist", `{"name":"雨"}`, `{"name":"-雨"}`, `netease_music.create_playlist 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"netease_music.daily", `{"offset":1,"limit":20}`, `{"extra":1}`, `netease_music.daily 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"netease_music.delete_playlist", `{"playlistId":"123"}`, `{}`, `请使用搜索或列表返回的标识 playlistId，不要使用播放网址中的数字`},
		{"netease_music.like", `{"songId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, `{}`, `请使用搜索或列表返回的标识 songId，不要使用播放网址中的数字`},
		{"netease_music.liked", `{"offset":1,"limit":20}`, `{"extra":1}`, `netease_music.liked 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"netease_music.lyrics", `{"songId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, `{}`, `请使用搜索或列表返回的标识 songId，不要使用播放网址中的数字`},
		{"netease_music.playlist", `{"playlistId":"123"}`, `{}`, `请使用搜索或列表返回的标识 playlistId，不要使用播放网址中的数字`},
		{"netease_music.playlists", `{"type":"created"}`, `{"type":"all"}`, `netease_music.playlists 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"netease_music.recent", `{"offset":1,"limit":20}`, `{"extra":1}`, `netease_music.recent 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"netease_music.remove_song", `{"songId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","playlistId":"123"}`, `{}`, `请使用搜索或列表返回的标识 songId playlistId，不要使用播放网址中的数字`},
		{"netease_music.search", `{"type":"song","query":"雨"}`, `{"type":"song","query":"-雨"}`, `netease_music.search 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"netease_music.unlike", `{"songId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, `{}`, `请使用搜索或列表返回的标识 songId，不要使用播放网址中的数字`},
		{"reminders.complete", `{"reminderId":"r","completed":true}`, `{"reminderId":"r","completed":1}`, `reminders.complete 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"reminders.create", `{"title":"会","priority":5}`, `{"title":"会","due":null}`, `reminders.create 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"reminders.delete", `{"reminderId":"r"}`, `{"reminderId":""}`, `reminders.delete 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"reminders.list", `{"completed":false}`, `{"completed":0}`, `reminders.list 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"reminders.update", `{"reminderId":"r","due":null}`, `{"reminderId":"r"}`, `reminders.update 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"weread.book", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：`},
		{"weread.chapters", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：offset limit`},
		{"weread.friends", `{"offset":1,"limit":20}`, `{"extra":1}`, `weread.friends 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"weread.highlights", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：offset limit`},
		{"weread.notebooks", `{"lastSort":1}`, `{"lastSort":-1}`, `weread.notebooks 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"weread.popular_highlights", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：chapterUid offset limit`},
		{"weread.progress", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：`},
		{"weread.reading_detail", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：offset limit`},
		{"weread.recommend", `{"offset":1,"limit":20}`, `{"extra":1}`, `weread.recommend 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"weread.reviews", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：offset synckey limit reviewListType`},
		{"weread.search", `{"query":"树"}`, `{"query":"邮箱"}`, `query 仅填书名、作者或关键词，不带私人资料`},
		{"weread.shelf", `{"offset":1,"limit":20}`, `{"extra":1}`, `weread.shelf 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"weread.similar", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：sessionId offset limit`},
		{"weread.stats", `{"mode":"weekly"}`, `{"mode":"daily"}`, `weread.stats 参数不符，请按 connector.list_commands 提供的必填字段和类型调用`},
		{"weread.thoughts", `{"bookId":"a_1"}`, `{"bookId":"a@1"}`, `bookId 为搜索返回的字符串。可选字段：synckey limit`},
		{"zhihu.collections", `{"limit":50}`, `{"limit":51}`, `zhihu.collections 的 limit 须为 1–50 的 JSON 整数，例如 {"limit":10}，不要加引号。也可省略 limit`},
		{"zhihu.favlist_contents", `{"favlistUrlToken":7,"limit":50}`, `{"favlistUrlToken":7,"limit":51}`, `zhihu.favlist_contents 的 limit 须为 1–50 的 JSON 整数，例如 {"limit":10}，不要加引号。也可省略 limit`},
		{"zhihu.favlists", `{"limit":50}`, `{"limit":51}`, `zhihu.favlists 的 limit 须为 1–50 的 JSON 整数，例如 {"limit":10}，不要加引号。也可省略 limit`},
		{"zhihu.followees", `{"offset":0,"limit":50}`, `{"offset":0,"limit":51}`, `zhihu.followees 的 limit 须为 1–50 的 JSON 整数，例如 {"limit":10}，不要加引号。也可省略 limit`},
		{"zhihu.hot_list", `{"limit":30}`, `{"limit":31}`, `zhihu.hot_list 的 limit 须为 1–30 的 JSON 整数，例如 {"limit":10}，不要加引号。也可省略 limit`},
		{"zhihu.question_answers", `{"questionUrl":"https://www.zhihu.com/question/123","limit":50}`, `{"questionUrl":"https://www.zhihu.com/question/123","limit":51}`, `zhihu.question_answers 的 limit 须为 1–50 的 JSON 整数，例如 {"limit":10}，不要加引号。也可省略 limit`},
		{"zhihu.search", `{"query":"树","limit":10}`, `{"query":"树","limit":11}`, `zhihu.search 的 limit 须为 1–10 的 JSON 整数，例如 {"limit":10}，不要加引号。也可省略 limit`},
	}
	covered := make(map[string]bool)
	for _, tc := range cases {
		covered[tc.op] = true
		t.Run(tc.op, func(t *testing.T) {
			if err := (Invocation{Arguments: []byte(tc.accept)}).ValidateBuiltin(tc.op); err != nil {
				t.Fatal(err)
			}
			err := (Invocation{Arguments: []byte(tc.reject)}).ValidateBuiltin(tc.op)
			if !errors.Is(err, ErrInvalidInvocation) || err.Error() != ErrInvalidInvocation.Error()+": "+tc.reason {
				t.Fatalf("got %v, want %s", err, tc.reason)
			}
		})
	}
	for family, group := range builtins {
		for method, spec := range group.operations {
			name := family + "." + method
			if !covered[name] || spec.validate == nil {
				t.Errorf("%s needs a validator and both input examples", name)
			}
		}
	}

}

func TestOperationErrors(t *testing.T) {
	for _, tc := range []struct{ op, body, reason string }{
		{"mail.send", `{"to":[]}`, "to 为非空邮箱地址数组，收件、抄送和密送合计最多 50 个，subject 为不超过 180 字的单行主题，body 为纯文本"},
		{"mail.send", `{"to":["a@example.org"],"subject":"a","body":" "}`, `邮件正文须为 1–16384 字节的纯文本，换行用 \n`},
		{"weread.reviews", `{"bookId":"abc","offset":100}`, "公开点评最多查看前 100 条"},
		{"zhihu.search", `{"query":"a","offset":0}`, "zhihu.search 不接受 offset，请移除该字段"},
		{"zhihu.followees", `{"offset":-1}`, "offset 须为非负 JSON 整数，翻页时使用上次返回的 nextOffset"},
		{"zhihu.search", `{"query":""}`, "zhihu.search 参数不符，请按 connector.list_commands 的说明传入 query limit"},
		{"kuaidi100.estimate_time_with_logistic", `{"logistic":[{}]}`, "每条轨迹只填 time、context、status"},
		{"unknown", `{}`, "unknown 参数不符，请按 connector.list_commands 提供的必填字段和类型调用"},
	} {
		err := (Invocation{Arguments: []byte(tc.body)}).ValidateBuiltin(tc.op)
		if !errors.Is(err, ErrInvalidInvocation) || err.Error() != ErrInvalidInvocation.Error()+": "+tc.reason {
			t.Errorf("%s: got %v, want %s", tc.op, err, tc.reason)
		}
	}
	for _, tc := range []struct{ op, body string }{{"zhihu.unknown", "{}"}, {"mail.search", `{"query":"a","query":"b"}`}} {
		if err := (Invocation{Arguments: []byte(tc.body)}).ValidateBuiltin(tc.op); err != ErrInvalidInvocation {
			t.Errorf("%s: %v", tc.op, err)
		}
	}
}

func TestDeviceOperationReceipts(t *testing.T) {
	const event = `{"event":{"id":"e","calendarId":"c","allDay":true,"start":"2026-01-01","end":"2026-01-02"}}`
	const reminder = `{"reminder":{"id":"r","listId":"l"}}`
	const deleted = `{"deleted":true}`
	for _, tc := range []struct {
		op, receipt, key string
		write, snapshot  bool
	}{
		{"calendar.list_events", `{"events":[]}`, "events", false, true},
		{"calendar.create_event", event, "event", true, false},
		{"calendar.update_event", event, "event", true, false},
		{"calendar.delete_event", deleted, "deleted", true, false},
		{"reminders.list", `{"reminders":[]}`, "reminders", false, true},
		{"reminders.create", reminder, "reminder", true, false},
		{"reminders.update", reminder, "reminder", true, false},
		{"reminders.complete", reminder, "reminder", true, false},
		{"reminders.delete", deleted, "deleted", true, false},
		{"maps.current_location", `{"latitude":1,"longitude":2,"accuracyMeters":3}`, "accuracyMeters", false, false},
		{"maps.search", `{"places":[]}`, "places", false, false},
		{"maps.directions", `{"durationSeconds":10}`, "durationSeconds", false, false},
	} {
		t.Run(tc.op, func(t *testing.T) {
			q := DeviceRequest{Operation: tc.op, Write: tc.write, Input: json.RawMessage(`{"start":"2026-01-01","end":"2026-01-02"}`)}
			raw, err := q.LiveOutput(DeviceResult{Status: "ok", Output: json.RawMessage(tc.receipt)})
			var obj map[string]json.RawMessage
			if err != nil || json.Unmarshal(raw, &obj) != nil || obj[tc.key] == nil {
				t.Fatalf("live: %s %v", raw, err)
			}
			if _, err = q.LiveOutput(DeviceResult{Status: "ok", Output: json.RawMessage("{}")}); err != ErrResponseWithheld {
				t.Fatal(err)
			}
			raw, err = q.SnapshotOutput(json.RawMessage(`{"rangeStart":"2026-01-01","rangeEnd":"2026-01-02"}`), time.Unix(1, 0).UTC())
			if !tc.snapshot {
				if err != ErrOffline {
					t.Fatal(err)
				}
				return
			}
			obj = nil
			if err != nil || json.Unmarshal(raw, &obj) != nil || obj[tc.key] == nil || string(obj["source"]) != `"snapshot"` {
				t.Fatalf("snapshot: %s %v", raw, err)
			}
		})
	}
}

func TestInvocationModeHonorsHostRestrictions(t *testing.T) {
	for _, tc := range []struct {
		mode, source, declared string
		restricted             bool
		want                   string
	}{
		{"deny", "user_override", "allow", false, "allow"},
		{"ask", "user_override", "deny", false, "deny"},
		{"deny", "user_override", "allow", true, "deny"},
		{"allow", "user_override", "ask", true, "deny"},
		{"allow", "user_override", "ask", false, "allow"},
		{"deny", "default", "allow", false, "deny"},
		{"deny", "", "allow", false, "deny"},
		{"deny", "user_override", "", false, ""},
	} {
		m := MethodPermission{Key: "read", Mode: tc.mode, ModeSource: tc.source, Restricted: tc.restricted}
		tree := MethodPermissionSnapshot{Sections: []MethodPermissionSection{{Groups: []MethodPermissionGroup{{Methods: []MethodPermission{m}}}}}}
		got, err := tree.InvocationMode(m.Key, tc.declared, true)
		if got != tc.want || (tc.want == "") != errors.Is(err, ErrUnavailable) || tc.want != "" && err != nil {
			t.Fatal(tc, got, err)
		}
	}
}
