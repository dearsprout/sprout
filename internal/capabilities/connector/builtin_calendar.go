package connector

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"
)

var calendarOperations = map[string]operation{
	"list_events":  {validate: device("start end", "query", calendarRange), live: liveEvents, snapshot: snapshotEvents},
	"create_event": {validate: device("title start end allDay", "location notes url calendarId alertMinutes recurrence", func(f fields) bool { return f.eventTimes() && f.intList("alertMinutes", 0, 525600, 10) && f.recurs() }), live: liveEvent},
	"update_event": {validate: device("eventId span", "occurrenceStart title start end allDay location notes url calendarId alertMinutes", func(f fields) bool {
		return f.eventTarget() && !f.shape("eventId span", "occurrenceStart") && f.eventTimes() && f.intList("alertMinutes", 0, 525600, 10)
	}), live: liveEvent},
	"delete_event": {validate: device("eventId span", "occurrenceStart", func(f fields) bool { return f.eventTarget() }), live: liveDelete},
}

func calendarRange(f fields) bool {
	a, b := f.text("start"), f.text("end")
	start, ok := deviceDate(a, len(a) == 10)
	end, ok2 := deviceDate(b, len(b) == 10)
	return ok && ok2 && (len(a) == 10) == (len(b) == 10) && !end.Before(start) && end.Sub(start) <= 366*24*time.Hour
}

func (f fields) intList(key string, low, high int, maxCount int) bool {
	if f[key] == nil {
		return true
	}
	var list []json.RawMessage
	if json.Unmarshal(f[key], &list) != nil || len(list) > maxCount {
		return false
	}
	seen := map[int]bool{}
	for _, v := range list {
		n, err := strconv.Atoi(string(v))
		if err != nil || n < low || n > high || seen[n] {
			return false
		}
		seen[n] = true
	}
	return key != "weekdays" || len(list) > 0
}

func (f fields) recurs() bool {
	if f["recurrence"] == nil {
		return true
	}
	obj, err := parseObject(f["recurrence"])
	r := fields(obj)
	if err != nil || !r.shape("frequency", "interval weekdays until count") || !slices.Contains([]string{"daily", "weekly", "monthly", "yearly"}, r.text("frequency")) ||
		!r.number("interval", 1, 999, true) || !r.number("count", 1, 10000, true) || !r.intList("weekdays", 1, 7, 7) {
		return false
	}
	if r["until"] != nil {
		s := r.text("until")
		_, ok := deviceDate(s, true)
		return ok && r["count"] == nil && s >= f.text("start")[:10]
	}
	return true
}

func (f fields) eventTimes() bool {
	start, end := f.text("start"), f.text("end")
	if !f.date("start") || !f.date("end") {
		return false
	}
	if f["allDay"] != nil {
		for _, s := range []string{start, end} {
			if s != "" && (len(s) == 10) != f.bool("allDay") {
				return false
			}
		}
	}
	return start == "" || end == "" || validInterval(start, end, len(start) == 10)
}

func (f fields) eventTarget() bool {
	return f.date("occurrenceStart") && slices.Contains([]string{"this", "future"}, f.text("span"))
}

func snapshotEvents(v DeviceSnapshot, f fields, match func(...string) bool, out map[string]any) {
	loc := dateAt(v.RangeStart, time.UTC, false).Location()
	start, end := dateAt(f.text("start"), loc, false), dateAt(f.text("end"), loc, true)
	out["rangeStart"], out["rangeEnd"] = v.RangeStart, v.RangeEnd
	if start.Before(dateAt(v.RangeStart, loc, false)) || end.After(dateAt(v.RangeEnd, loc, true)) {
		out["notice"] = "查询超出了手机已同步的日期范围，只能显示已同步的日程。请打开手机上的 Sprout 查询其余日期。"
	}
	events := []Event{}
	for _, e := range v.Events {
		if dateAt(e.End, start.Location(), true).Before(start) || dateAt(e.Start, start.Location(), false).After(end) || !match(e.Title, e.Notes, e.Location, e.Calendar) {
			continue
		}
		e.limit()
		events = append(events, e)
	}
	addItems(out, "events", events, len(v.Events) >= 1000)
}

func liveEvents(reply *deviceReply, out map[string]any) (json.RawMessage, error) {
	if reply.Events == nil {
		return nil, ErrResponseWithheld
	}
	for i := range reply.Events {
		e := &reply.Events[i]
		e.limit()
		if !e.valid() {
			return nil, ErrResponseWithheld
		}
	}
	addItems(out, "events", reply.Events, reply.Truncated)
	return nil, nil
}

func liveEvent(reply *deviceReply, out map[string]any) (json.RawMessage, error) {
	reply.Event.limit()
	if !reply.Event.valid() {
		return nil, ErrResponseWithheld
	}
	out["event"] = reply.Event
	return nil, nil
}
