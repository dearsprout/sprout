package cli

import (
	"slices"
	"testing"
)

// A host that only reaches the provider through a proxy must share it with
// both the sign-in and the later calls.
func TestCLIProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:10809")
	t.Setenv("NO_PROXY", "localhost")
	t.Setenv("ALL_PROXY", "")
	env := (&Runtime{}).environment("/tmp/home")
	for _, want := range []string{"HTTPS_PROXY=http://127.0.0.1:10809", "NO_PROXY=localhost"} {
		if !slices.Contains(env, want) {
			t.Fatal(want, env)
		}
	}
	if slices.Contains(env, "ALL_PROXY=") {
		t.Fatal(env)
	}
}
