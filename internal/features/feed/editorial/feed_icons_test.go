package editorial

import (
	"encoding/json"
	"testing"
	"time"
)

func TestUnitIgnoresOnlyMalformedIcon(t *testing.T) {
	for _, tc := range []struct {
		extra, want string
		reject      bool
	}{
		{`"icon":"bell",`, "bell", false},
		{`"icon":"Bell",`, "", false},
		{`"icon":["bell"],`, "", false},
		{`"icon":{"name":"bell"},`, "", false},
		{`"icon":true,"unknown":"bell",`, "", true},
	} {
		raw := json.RawMessage(`{"posts":[{` + tc.extra + `"title":"阅读","body_md":"正文","category":"书","why_did_i_see_this":"偏好","sources":[],"time_sensitivity":"recent_90d"}]}`)
		us, err := units(raw, 1)
		if (err != nil) != tc.reject {
			t.Fatalf("%s: %v", tc.extra, err)
		}
		if !tc.reject {
			d, _, err := us[0].publish(material{}, time.Now())
			if err != nil || string(d.Icon) != tc.want {
				t.Fatalf("%s: icon=%q error=%v", tc.extra, d.Icon, err)
			}
		}
	}
}
