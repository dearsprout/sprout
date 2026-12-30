package connector

import (
	"encoding/json"
	"slices"
)

var reminderOperations = map[string]operation{
	"list":     {validate: device("", "listId completed query", nil), live: liveReminders, snapshot: snapshotReminders},
	"create":   {validate: device("title", "notes due listId priority", func(f fields) bool { return f.reminder(false) }), live: liveReminder},
	"update":   {validate: device("reminderId", "title notes due listId priority", func(f fields) bool { return len(f) > 1 && f.reminder(true) }), live: liveReminder},
	"complete": {validate: device("reminderId completed", "", nil), live: liveReminder},
	"delete":   {validate: device("reminderId", "", nil), live: liveDelete},
}

func (f fields) reminder(update bool) bool {
	if f["priority"] != nil && !slices.Contains([]string{"0", "1", "5", "9"}, string(f["priority"])) {
		return false
	}
	return update && string(f["due"]) == "null" || f.date("due")
}

func snapshotReminders(v DeviceSnapshot, f fields, match func(...string) bool, out map[string]any) {
	items := []Reminder{}
	if f.bool("completed") {
		out["notice"] = "手机只同步未完成的提醒事项。请打开手机上的 Sprout 查询已完成的项目。"
	} else {
		for _, r := range v.Reminders {
			if list := f.text("listId"); list != "" && r.ListID != list || !match(r.Title, r.Notes, r.List) {
				continue
			}
			r.limit()
			items = append(items, r)
		}
	}
	addItems(out, "reminders", items, len(v.Reminders) >= 1000)
}

func liveReminders(reply *deviceReply, out map[string]any) (json.RawMessage, error) {
	if reply.Reminders == nil {
		return nil, ErrResponseWithheld
	}
	for i := range reply.Reminders {
		r := &reply.Reminders[i]
		r.limit()
		if !r.valid() {
			return nil, ErrResponseWithheld
		}
	}
	addItems(out, "reminders", reply.Reminders, reply.Truncated)
	return nil, nil
}

func liveReminder(reply *deviceReply, out map[string]any) (json.RawMessage, error) {
	reply.Reminder.limit()
	if !reply.Reminder.valid() {
		return nil, ErrResponseWithheld
	}
	out["reminder"] = reply.Reminder
	return nil, nil
}
