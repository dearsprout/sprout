package job

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// A calendar field fits into 60 bits. An unrestricted day field changes
// how day-of-month and day-of-week combine, even when the bit sets match.
type calendarField struct {
	values       uint64
	unrestricted bool
}

func (f calendarField) includes(n int) bool { return f.values&(uint64(1)<<n) != 0 }

func parseCalendarField(text string, low, high int, names string) (calendarField, error) {
	var f calendarField
	number := func(s string) (int, error) {
		if len(s) == 3 && names != "" {
			for i, name := range strings.Fields(names) {
				if strings.EqualFold(s, name) {
					return low + i, nil
				}
			}
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < low || n > high {
			return 0, fmt.Errorf("invalid calendar value %q", s)
		}
		return n, nil
	}
	for _, term := range strings.Split(text, ",") {
		span, stepText, by := strings.Cut(term, "/")
		step := 1
		if by {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return f, errors.New("invalid calendar step")
			}
			step = n
		}
		start, end := low, high
		if span == "*" || span == "?" {
			f.unrestricted = f.unrestricted || step == 1
		} else {
			a, b, ranged := strings.Cut(span, "-")
			var err error
			if start, err = number(a); err != nil {
				return f, err
			}
			if ranged {
				if end, err = number(b); err != nil {
					return f, err
				}
				if end < start {
					return f, errors.New("descending calendar range")
				}
			} else if !by {
				end = start
			}
		}
		for i := start; ; i += step {
			f.values |= uint64(1) << i
			if step > end-i {
				break
			}
		}
	}
	return f, nil
}

// NextCron evaluates a five-field calendar in local time and returns a UTC
// instant. Walk real minutes on matching days so skipped and repeated wall
// times at a daylight-saving transition need no synthetic correction.
func NextCron(expr, zone string, after time.Time) (time.Time, error) {
	parts := strings.Fields(expr)
	if len(parts) != 5 || len(expr) > 120 {
		return time.Time{}, errors.New("cron expression requires five fields")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse cron expression: %w", err)
	}
	var fields [5]calendarField
	for i, spec := range []struct {
		min, max int
		names    string
	}{
		{0, 59, ""}, {0, 23, ""}, {1, 31, ""}, {1, 12, "jan feb mar apr may jun jul aug sep oct nov dec"}, {0, 6, "sun mon tue wed thu fri sat"},
	} {
		fields[i], err = parseCalendarField(parts[i], spec.min, spec.max, spec.names)
		if err != nil {
			return time.Time{}, fmt.Errorf("parse cron expression: %w", err)
		}
	}
	minute, hour, dom, month, dow := fields[0], fields[1], fields[2], fields[3], fields[4]
	next := after.In(loc)
	next = next.Add(time.Minute - time.Duration(next.Second())*time.Second - time.Duration(next.Nanosecond()))
	limit := next.Year() + 5
	for next.Year() <= limit {
		y, m, day := next.Date()
		md, wd := dom.includes(day), dow.includes(int(next.Weekday()))
		match := md || wd
		if dom.unrestricted || dow.unrestricted {
			match = md && wd
		}
		if !match || !month.includes(int(m)) {
			tomorrow := time.Date(y, m, day+1, 0, 0, 0, 0, loc)
			if tomorrow.After(next) {
				next = tomorrow
				continue
			}
		} else if hour.includes(next.Hour()) && minute.includes(next.Minute()) {
			return next.UTC(), nil
		}
		next = next.Add(time.Minute)
	}
	return time.Time{}, errors.New("cron has no next occurrence")
}
