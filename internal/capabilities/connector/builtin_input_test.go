package connector

import "testing"

func TestBuiltinInput(t *testing.T) {
	for _, tc := range []struct {
		op, body string
		valid    bool
	}{
		{"calendar.list_events", `{"start":"2024-01-01","end":"2025-01-02"}`, false},
		{"calendar.create_event", `{"title":"周会","start":"2026-12-22T10:00:00+08:00","end":"2026-12-22T11:00:00+08:00","allDay":false,"recurrence":{"frequency":"weekly","weekdays":[2],"count":3}}`, true},
		{"calendar.create_event", `{"title":"a","allDay":true,"start":"2026-12-01","end":"2026-12-02","recurrence":{"frequency":"weekly","weekdays":[8]}}`, false},
		{"calendar.update_event", `{"eventId":"a","span":"this","title":"下午茶"}`, true},
		{"calendar.delete_event", `{"eventId":"a","span":"all"}`, false},
		{"reminders.list", `{"completed":false}`, true},
		{"reminders.create", `{"title":"x","due":"2026-12-21T00:12"}`, false},
		{"reminders.update", `{"reminderId":"a","due":null}`, true},
		{"reminders.complete", `{"reminderId":"a","completed":"true"}`, false},
		{"reminders.delete", `{"reminderId":"a","listId":"b"}`, false},
		{"maps.search", `{"query":"茶馆","near":{"latitude":95,"longitude":10}}`, false},
		{"maps.directions", `{"to":{"text":"车站"},"mode":"transit","from":{"latitude":39,"longitude":100}}`, true},
		{"maps.current_location", `{"other":true}`, false},
		{"zhihu.search", `{"query":"a","query":"b"}`, false},
		{"zhihu.search", `{"query":"a","limit":10}`, true},
		{"zhihu.search", `{"query":"a","limit":11}`, false},
		{"zhihu.hot_list", `{"limit":30}`, true},
		{"zhihu.hot_list", `{"limit":31}`, false},
		{"zhihu.hot_list", `{"offset":0}`, false},
		{"zhihu.question_answers", `{"questionUrl":"https://www.zhihu.com/question/123"}`, true},
		{"zhihu.favlist_contents", `{"favlistUrlToken":123}`, true},
		{"zhihu.favlists", `{}`, true},
		{"zhihu.followees", `{"offset":10}`, true},
		{"zhihu.followees", `{"offset":20,"limit":50}`, true},
		{"zhihu.followees", `{"offset":-1}`, false},
		{"zhihu.followees", `{"limit":51}`, false},
		{"zhihu.followees", `{"limit":0}`, false},
		{"zhihu.followees", `{"limit":1.5}`, false},
		{"zhihu.collections", `{"credential":"no"}`, false},
	} {
		if err := (Invocation{Arguments: []byte(tc.body)}).ValidateBuiltin(tc.op); (err == nil) != tc.valid {
			t.Error(tc.op, tc.body)
		}
	}
}
