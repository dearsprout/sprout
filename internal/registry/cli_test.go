package registry

import (
	"slices"
	"testing"
	"testing/fstest"
)

func TestCLIPrivatePackagesIndependentOfAgentReload(t *testing.T) {
	builtin := fstest.MapFS{"connectors/example/manifest.yaml": {Data: []byte("builtin")}}
	private := fstest.MapFS{"connectors/bad/connector.yaml": {Data: []byte("bad: [")}, "connectors/example/manifest.yaml": {Data: []byte("override")}}
	if _, err := Load([]Level{{"instance", private}}); err != nil {
		t.Fatal(err)
	}
	ids, err := CLIConnectors(builtin, private)
	if err != nil || !slices.Equal(ids, []string{"bad", "example"}) {
		t.Fatal(ids, err)
	}
}
