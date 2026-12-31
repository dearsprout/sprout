package dispatch

import (
	"testing"

	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestNamespaceArrayDecoding(t *testing.T) {
	fields := []rttool.Field{{Name: "paths", Kind: "string_array", Required: true}}
	for _, raw := range []string{`{"paths":["setup"]}`, `{"paths":"[\"setup\"]"}`} {
		c := rttool.Call{}
		c.Arguments = raw
		a, e := namespaceArguments(fields, c)
		if e != nil || string(a["paths"]) != `["setup"]` {
			t.Fatal(raw, e)
		}
	}
}
