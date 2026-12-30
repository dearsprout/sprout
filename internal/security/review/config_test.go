package review

import (
	"testing"
)

func TestConfigRejectsUnsupportedCapabilitiesAndPaths(t *testing.T) {
	base := func() SecurityConfig {
		c := DefaultSecurityConfig()
		c.Services["model"] = ModelServiceConfig{Concurrency: 1, Protocol: "systemone", BaseURL: "http://127.0.0.1:8080", Model: "fixed"}
		return c
	}
	for _, change := range []func(*SecurityConfig){func(c *SecurityConfig) { c.Storage.LogsDir = "../escape" }, func(c *SecurityConfig) { c.Storage.LogsDir = "/tmp/global" }, func(c *SecurityConfig) { c.Approval.Model.Enabled = true; c.Approval.Model.Service = "absent" }, func(c *SecurityConfig) { c.Approval.OnModelError = "allow" }, func(c *SecurityConfig) { c.NetworkEgress.OnError = "allow" }, func(c *SecurityConfig) { c.PromptInjection.OnError = "allow" }} {
		c := base()
		change(&c)
		if c.Validate() == nil {
			t.Fatal("accepted unsupported configuration")
		}
	}
	c := base()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(c.ActiveServices()) != 0 {
		t.Fatal("unused model active")
	}
	for _, domain := range []*ReviewConfig{&c.ContentSafety.ReviewConfig, &c.PromptInjection.ReviewConfig, &c.NetworkEgress} {
		if domain.Enabled {
			t.Fatal("optional check enabled by default")
		}
		domain.Enabled, domain.Service = true, "model"
	}
	if err := c.Validate(); err != nil {
		t.Fatal("System One review", err)
	}
	c = base()
	c.Approval.Model.Enabled = true
	c.Approval.Model.Service = "model"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if !c.ActiveServices()["model"] {
		t.Fatal("enabled service inactive")
	}
}
