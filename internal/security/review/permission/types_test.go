package permission

import "testing"

func TestWebsiteDefaultToggleContract(t *testing.T) {
	no := false
	for _, tc := range []struct {
		c    RuleChange
		want bool
	}{
		{RuleChange{Revision: 1, DefaultEnabled: &no}, true},
		{RuleChange{Revision: 1, Mode: Deny}, true},
		{RuleChange{Revision: 1, Mode: Deny, DefaultEnabled: &no}, false},
		{RuleChange{Revision: 1}, false},
		{RuleChange{DefaultEnabled: &no}, false},
	} {
		if got := tc.c.Valid(); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	if (RuleChange{Revision: 1, DefaultEnabled: &no}).ValidPublicSearch() {
		t.Fatal("website toggle accepted for public search")
	}
}
