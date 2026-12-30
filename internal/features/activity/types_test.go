package activity

import (
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"

	"strings"
	"testing"
)

func TestSafeRedactsSecretsAndBoundsUnicode(t *testing.T) {
	for _, source := range []string{`{"nested":{"apiKey":"very-private","auth":{"access_token":"very-private"}},"body":"Authorization: Bearer very-private"}`, "password=very-private&x=ok", "access_token=very-private", "Authorization: Bearer very-private"} {
		got := activitydata.Safe(source, 1000)
		if strings.Contains(got, "very-private") {
			t.Fatalf("secret not redacted: %s", got)
		}
	}
	if got := activitydata.Clip("甲😀乙", 2); got != "甲😀\n[内容截断]" {
		t.Fatal(got)
	}
}
