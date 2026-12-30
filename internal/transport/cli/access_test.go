package cli

import (
	"bytes"
	"os"
	"testing"

	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func TestAccessTokenDoesNotWriteToPipes(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	host := control.Host{
		Defaults: func(string, string) (control.Defaults, error) { return control.Defaults{}, nil },
		Load: func(string, string, map[string]string) (control.Instance, error) {
			t.Fatal("loaded credentials for nonterminal output")
			return control.Instance{}, nil
		},
	}
	for _, args := range [][]string{{"access-token"}, {"access-token", "rotate"}, {"access-token", "--json"}, {"access-token", "unexpected"}} {
		var stderr bytes.Buffer
		if code := ExitCode(Run(t.Context(), host, args, w, &stderr)); code != 2 || stderr.Len() != 0 {
			t.Fatalf("invalid nonterminal result %d", code)
		}
	}
}
