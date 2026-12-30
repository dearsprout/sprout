package chat

import (
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common/testdata/queryplan"
	"testing"
)

func TestVisibilityPlans(t *testing.T) {
	check := queryplan.Checker(t)
	check("active_sessions_by_update", "SELECT session_id FROM active_sessions ORDER BY updated_at DESC, session_id LIMIT 20")
	check("active_goals_by_update", "SELECT goal_id FROM active_goals WHERE session_id=? ORDER BY updated_at DESC,goal_id LIMIT 20", "sid")
	check("session_events_by_event", searchMessagesSQL, "%term%", 30)
}
