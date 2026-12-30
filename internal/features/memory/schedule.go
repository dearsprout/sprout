package memory

import (
	"time"

	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

const (
	memoryQuiet = 5 * time.Minute
	memoryPoll  = 30 * time.Second
)

// A local day closes at the following midnight. Use calendar dates for
// scheduling and a half-open interval for reads, including 23/25-hour days.
func memoryDue(day time.Time) time.Time {
	next := day.AddDate(0, 0, 1)
	return time.Date(next.Year(), next.Month(), next.Day(), 2, 30, 0, 0, day.Location())
}

// A failed session must not hold up another session or a new head.
func nextMemoryReview(p memorydata.MemoryProgress, heads []memorydata.MemoryHead) (memorydata.MemoryHead, time.Time) {
	var selected memorydata.MemoryHead
	var due time.Time
	for _, h := range heads {
		if h.Busy || h.Seq <= p.Reviewed[h.Session] {
			continue
		}
		at := h.At.Add(memoryQuiet)
		if r := p.ReviewRetries[h.Session]; r.Head == h.Seq && r.Next.After(at) {
			at = r.Next
		}
		if due.IsZero() || at.Before(due) {
			selected, due = h, at
		}
	}
	return selected, due
}

func memoryRetryAfter(previous memorydata.MemoryRetry, head int64, now time.Time) memorydata.MemoryRetry {
	date := now.Format(time.DateOnly)
	r := memorydata.MemoryRetry{Day: date, Head: head, Failures: 1, Next: now.Add(15 * time.Minute)}
	if previous.Day == date && previous.Head == head {
		r.Failures += previous.Failures
	}
	if r.Failures >= 3 {
		r.Next = memoryDue(now)
	}
	return r
}

type plan struct {
	job.Decision
	day    time.Time
	head   int64
	window memorydata.MemoryWindow
	retry  memorydata.MemoryRetry
}

func decide(p memorydata.MemoryProgress, heads []memorydata.MemoryHead, mode string, now time.Time) (plan, error) {
	loc := now.Location()
	var day, due time.Time
	var head int64
	var q memorydata.MemoryWindow
	retry := p.NightlyRetry
	if mode == memorydata.Nightly {
		var err error
		day, err = time.ParseInLocation(time.DateOnly, p.Day, loc)
		if err != nil {
			return plan{}, err
		}
		q = memorydata.MemoryWindow{After: p.Through, From: day, Until: day.AddDate(0, 0, 1)}
		due = memoryDue(day)
		if retry.Next.After(due) {
			due = retry.Next
		}
	} else {
		var h memorydata.MemoryHead
		h, due = nextMemoryReview(p, heads)
		day, head, retry = h.At.In(loc), h.Seq, p.ReviewRetries[h.Session]
		q = memorydata.MemoryWindow{After: p.Reviewed[h.Session], Session: h.Session}
	}

	d := job.Decision{Next: due, Reason: mode}
	switch {
	case due.IsZero():
		d.Reason = "no_unread"
	case now.Before(due):
		d.Reason = "waiting"
	default:
		d.Admit = true
	}
	return plan{d, day, head, q, retry}, nil
}
