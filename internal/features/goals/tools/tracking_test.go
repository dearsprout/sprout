package tools

import (
	"testing"
	"time"

	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestTrackingFollowUpArguments(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{}`, "preserve"}, {`{"follow_up_at":""}`, "preserve"}, {`{"follow_up_at":null}`, "clear"},
		{`{"follow_up_at":"2031-06-01T18:00:00+08:00"}`, "2031-06-01T10:00:00Z"},
		{`{"follow_up_at":"2031-06-01"}`, "invalid"}, {`{"follow_up_at":1}`, "invalid"},
	} {
		a, err := rttool.DecodeArguments(tc.raw, 1024)
		if err != nil {
			t.Fatal(err)
		}
		a, err = rttool.ValidateArguments([]rttool.Field{followUpField()}, a)
		got := "invalid"
		if err == nil {
			at, err := followUp(a)
			switch {
			case err != nil:
			case at == nil:
				got = "preserve"
			case *at == nil:
				got = "clear"
			default:
				got = (*at).UTC().Format(time.RFC3339)
			}
		}
		if got != tc.want {
			t.Errorf("%s: got %s want %s", tc.raw, got, tc.want)
		}
	}
}
