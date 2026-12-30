package tools

import "testing"

func TestJSONObjectIgnoresFences(t *testing.T) {
	for raw, want := range map[string]string{
		"{\"pass\":true}":                 "{\"pass\":true}",
		"```json\n{\"a\":{\"b\":1}}\n```": "{\"a\":{\"b\":1}}",
		"no object":                       "",
		"} {":                             "",
	} {
		if got := string(jsonObject(raw)); got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}
