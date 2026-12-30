package apischema

import (
	"os"
	"strings"
	"testing"
)

func TestHTTPRouteInventory(t *testing.T) {
	s, err := Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range s.Paths() {
		_, path, ok := strings.Cut(route, " ")
		if !ok || !strings.HasPrefix(path, "/api/v1/") && path != "/healthz" && !strings.HasPrefix(path, "/certificate/") {
			t.Errorf("unversioned API route %q", route)
		}
	}
	got := strings.Join(s.Paths(), "\n") + "\n"
	const file = "testdata/routes.txt"
	if os.Getenv("SPROUT_UPDATE_ROUTES") == "1" {
		if err := os.WriteFile(file, []byte(got), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("HTTP routes changed, review %s\n%s", file, got)
	}
	t.Logf("%d method/path pairs", len(s.Routes))
}
