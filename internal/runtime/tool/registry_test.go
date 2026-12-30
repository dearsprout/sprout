package tool

import (
	"testing"
)

func TestRegistryPreservesOrderOnUpdate(t *testing.T) {
	r := New[int]()
	r.Set("first", 1)
	r.Set("second", 2)
	r.Set("first", 3)
	names := r.Names()
	names[0] = "changed"
	if r.Len() != 2 || r.Names()[0] != "first" || r.Get("first") != 3 {
		t.Fatal("registration order or immutable names broken")
	}
}
func TestArgumentsRejectUnboundAndNullValues(t *testing.T) {
	fields := []Field{{Name: "body", Kind: "string", Required: true, Literal: true}}
	for _, raw := range []string{`{"body":null}`, `{"body":"x","unbound":true}`, `[]`, `{"body":3}`} {
		args, err := DecodeArguments(raw, 1024)
		if err == nil {
			_, err = ValidateArguments(fields, args)
		}
		if err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	args, err := DecodeArguments(`{"body":""}`, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ValidateArguments(fields, args); err != nil {
		t.Fatal("lost literal empty string", err)
	}
}
