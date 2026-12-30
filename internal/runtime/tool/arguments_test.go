package tool

import (
	"strings"
	"testing"
)

func TestTrailingObjectDelimiterHasPreciseError(t *testing.T) {
	_, err := DecodeArguments(`{"status":"blocked"}}`, 1024)
	if err == nil || !strings.Contains(err.Error(), "byte 21") || !strings.Contains(err.Error(), "trailing") {
		t.Fatal(err)
	}
}

func TestLiteralFieldsAreExplicit(t *testing.T) {
	for _, name := range []string{"body", "replacement", "text"} {
		raw := `{"` + name + `":"  "}`
		if _, err := ParseArguments([]Field{Required(name)}, raw); err == nil {
			t.Fatalf("%s accepted whitespace", name)
		}
		got, err := ParseArguments([]Field{RequiredLiteral(name)}, raw)
		if err != nil || got.Text(name) != "  " {
			t.Fatalf("%s lost literal: %q %v", name, got.Text(name), err)
		}
	}
}
