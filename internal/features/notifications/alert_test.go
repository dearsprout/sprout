package notifications

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
)

func TestAlert(t *testing.T) {
	type content = notificationsdata.Content
	for _, tc := range []struct {
		name  string
		input content
		title string
		body  string
	}{
		{"primary", content{Primary: true, SessionTitle: "主聊天", Text: "明天 **九点** 见 👋"}, "小豆", "明天 九点 见 👋"},
		{"side", content{SessionTitle: "周末\n旅行", Text: "看[行程](https://private.example/secret)"}, "周末 旅行", "看行程"},
		{"image", content{MediaType: "image/png", Text: "![私密图片](/api/v1/files/private)"}, "Sprout", "发来一张图片"},
		{"inline image", content{Text: "![图片](https://private.example/image)"}, "Sprout", "发来一张图片"},
		{"file", content{MediaType: "text/markdown"}, "Sprout", "发来一个文件"},
		{"audio", content{MediaType: "audio/wav"}, "Sprout", "[音频]"},
		{"video", content{MediaType: "video/mp4"}, "Sprout", "[视频]"},
		{"app", content{ReferenceKind: "app"}, "Sprout", "发来一个应用"},
		{"card", content{ReferenceKind: "widget", Text: "[[widget:0123456789abcdef0123456789abcdef]]"}, "Sprout", "发来一张卡片"},
		{"unknown", content{Text: "<think>秘密</think>"}, "Sprout", "有新消息"},
		{"primary approval", content{Primary: true, Approval: true, Text: "操作 https://private.example 命令参数"}, "小豆", "有一项操作等你确认"},
		{"side approval", content{Approval: true, SessionTitle: "周末旅行", Text: "命令参数"}, "周末旅行", "有一项操作等你确认"},
		{"edition", content{Headline: "**春天的第一场雨**", Text: "文章内容"}, "今日动态", "春天的第一场雨 · 3 篇"},
		{"edition missing", content{}, "今日动态", "3 篇"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := notificationsdata.Delivery{TargetKind: "session"}
			if strings.HasPrefix(tc.name, "edition") {
				row.TargetKind, row.NewCount = "feed", 3
			}
			got := buildAlert(row, tc.input, func() string { return "小豆" })
			if got.Title != tc.title || got.Body != tc.body {
				t.Fatal("unexpected notification preview")
			}
			request := notificationsdata.Request{TargetKind: row.TargetKind, Alert: got}
			for _, payload := range [][]byte{request.APNSPayload(), request.WebPushPayload()} {
				var wire struct {
					APS struct{ Alert notificationsdata.Alert }
				}
				if json.Unmarshal(payload, &wire) != nil || wire.APS.Alert != got {
					t.Fatal("alert changed during encoding")
				}
			}
		})
	}
	if got := buildAlert(notificationsdata.Delivery{}, content{Primary: true, SessionTitle: "主聊天"}, nil); got.Title != "Sprout" {
		t.Fatal("missing default title")
	}
}

func TestPreviewVisibleText(t *testing.T) {
	full := strings.Repeat("中文🌱", 40)
	for i, tc := range []struct{ input, want string }{
		{"# **标题**\n\n> [查看 *详情*](https://private.example/a_(b) \"秘密\")\n\n- `单词`  &amp; <b>强调</b>", "标题 查看 详情 单词 & 强调"},
		{"[链接][1]\n\n[1]: https://private.example/ \"不可见\"", "链接"},
		{"\u0001一\t\r\n二\u200b\u202e三\u007f 👨‍👩‍👧", "一 二三 👨‍👩‍👧"},
		{"<think>推理\n\n**私密**</think>答复<!--注释--><tool_call>参数</tool_call><tool_result>输出</tool_result>", "答复"},
		{"前<span hidden><span>私密</span>私密</span><script>脚本</script><span aria-hidden='true'>秘密</span>后", "前后"},
		{"前<analysis>没有闭合\n\n不能泄漏", "前"},
		{"前&lt;think&gt;内部&lt;/think&gt;后", "前后"},
		{"前 <https://private.example> 后<br/>另起一行", "前 后 另起一行"},
		{"[保留文字](<https://private.example>) 继续", "保留文字 继续"},
		{"好的 [[widget:0123456789abcdef0123456789abcdef]] \ue200cite\ue202turn42\ue201 结束", "好的 结束"},
		{"请查收 /api/v1/sessions/secret/artifacts/secret/content `artifact:秘密` https://private.example/key", "请查收"},
		{"[保存文件](artifact:secret) 确认", "保存文件 确认"},
		{full, full},
		{"**" + full + "再见**", full + "…"},
	} {
		if got := previewText(tc.input); got != tc.want || !utf8.ValidString(got) {
			t.Errorf("unexpected visible text in case %d", i)
		}
	}
}

func TestPreviewPayloadBoundsAndChannelIsolation(t *testing.T) {
	row := notificationsdata.Delivery{ID: "6748b4bf-9769-4543-8925-da44199ace6d", TargetKind: "session"}
	// Each ampersand takes six bytes after JSON escaping. Both fields also get an ellipsis.
	long := strings.Repeat("&", 2000)
	alert := buildAlert(row, notificationsdata.Content{SessionTitle: long, Text: long}, nil)
	want := strings.Repeat("&", 120) + "…"
	if alert.Title != want || alert.Body != want {
		t.Fatal("unexpected preview bounds")
	}
	request := notificationsdata.Request{ID: row.ID, TargetKind: row.TargetKind, Alert: alert, InstallationTag: InstallationTag("phone")}
	for _, tc := range []struct {
		channel  string
		payload  []byte
		overhead int
		tag      string
	}{
		{"APNs", request.APNSPayload(), 0, request.InstallationTag},
		// Web Push adds an 86-byte header, a delimiter and a 16-byte authentication tag.
		{"Web Push", request.WebPushPayload(), 103, ""},
	} {
		var wire struct {
			APS                                         struct{ Alert notificationsdata.Alert }
			TargetKind, NotificationID, InstallationTag string
		}
		t.Logf("%s JSON: %d bytes", tc.channel, len(tc.payload))
		if len(tc.payload)+tc.overhead > 4096 || json.Unmarshal(tc.payload, &wire) != nil ||
			wire.APS.Alert != alert || wire.TargetKind != row.TargetKind || wire.NotificationID != row.ID ||
			wire.InstallationTag != tc.tag || (tc.tag == "" && strings.Contains(string(tc.payload), "installationTag")) {
			t.Fatalf("invalid or oversized %s payload", tc.channel)
		}
	}
}
