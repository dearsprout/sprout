package schedules

import (
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"

	"errors"
	"github.com/dearsprout/sprout/internal/runtime/job"

	"strings"
	"time"
)

func Normalize(task *schedulesdata.Task, now time.Time) error {
	if task.SessionID == "" || strings.TrimSpace(task.Text) == "" {
		return errors.New("task requires a session and text")
	}
	if strings.TrimSpace(task.Title) == "" {
		task.Title = schedulesdata.DeriveTitle(task.Text)
		task.Summary = ""
	}
	if err := task.NormalizeDisplay(); err != nil {
		return err
	}
	if task.Interval < 0 || task.Interval > 31536000 {
		return errors.New("repeat interval must be between zero and one year")
	}
	if task.MaxRuns < 0 || task.MaxRuns > 0 && Kind(*task) == "once" {
		return errors.New("a positive run limit requires a repeating schedule")
	}
	if task.Mode == "" {
		task.Mode = schedulesdata.TaskReminder
	}
	if task.Mode != schedulesdata.TaskReminder && task.Mode != schedulesdata.TaskFollowup {
		return errors.New("task mode must be reminder or followup")
	}
	if task.PublicResearch && task.Mode != schedulesdata.TaskFollowup {
		return errors.New("public research requires followup mode")
	}
	if task.TimeZone == "" {
		task.TimeZone = "UTC"
	}
	if _, err := time.LoadLocation(task.TimeZone); err != nil {
		return errors.New("unknown task time zone")
	}
	if task.Cron != "" {
		next, err := job.NextCron(task.Cron, task.TimeZone, now)
		if err != nil {
			return err
		}
		if task.Interval != 0 {
			return errors.New("cron and interval cannot both be set")
		}
		if task.Due.IsZero() {
			task.Due = next
		}
	}
	if task.Due.IsZero() {
		return errors.New("task requires a due time or cron expression")
	}
	task.Due = task.Due.UTC().Truncate(time.Millisecond)
	if task.DeliveryDeadline != nil {
		deadline := task.DeliveryDeadline.UTC().Truncate(time.Millisecond)
		if task.Mode != schedulesdata.TaskReminder || Kind(*task) != "once" || !deadline.After(task.Due) || deadline.Year() < 1 || deadline.Year() > 9999 {
			return errors.New("delivery deadline must follow the due time of a one-time reminder")
		}
		task.DeliveryDeadline = &deadline
	}
	return nil
}

// RecoveryDelay applies after the model's own retries. Attempt 1 is the
// original scheduled run. Zero means the run must settle as failed.
func RecoveryDelay(attempt int) time.Duration {
	if attempt < 1 || attempt > 5 {
		return 0
	}
	return time.Minute << (attempt - 1)
}

func Kind(t schedulesdata.Task) string {
	switch {
	case t.Cron != "":
		return "cron"
	case t.Interval > 0:
		return "interval"
	default:
		return "once"
	}
}
