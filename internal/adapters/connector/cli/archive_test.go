//go:build darwin || linux

package cli

import (
	"bytes"
	"os"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector/cli/testdata/cliarchive"
)

func TestCLIInstallArchives(t *testing.T) {
	for _, zipFile := range []bool{true, false} {
		a := Archive{URL: "https://example.org/release.tar.gz", Path: "bin/gh"}
		if zipFile {
			a.URL = "https://example.org/release.zip"
		}
		for _, tc := range []struct {
			name     string
			link, ok bool
		}{{"bin/gh", false, true}, {"bin/gh", true, false}, {"../bin/gh", false, false}, {"/bin/gh", false, false}, {"bin/other", false, false}} {
			f, err := os.CreateTemp(t.TempDir(), "archive")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write(cliarchive.Build(t, zipFile, tc.name, tc.link)); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err = extract(t.Context(), f, a, &out)
			f.Close()
			if (err == nil) != tc.ok || tc.ok && out.String() != "sample" {
				t.Fatal(tc, err)
			}
		}
	}
}
