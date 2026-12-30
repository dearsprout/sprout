package config

import "testing"

func TestTextSelectionTimeoutRange(t *testing.T) {
	for value, valid := range map[string]bool{"1s": true, "10m": true, "10m1s": false, "500ms": false} {
		if err := (TextSelection{Timeout: value}).Validate(); (err == nil) != valid {
			t.Errorf("timeout %s: %v", value, err)
		}
	}
}
