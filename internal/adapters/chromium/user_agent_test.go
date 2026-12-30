package chromium

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestUserAgentOverride(t *testing.T) {
	version := browserVersion{Product: "HeadlessChrome/158.0.8315.0", UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) HeadlessChrome/158.0.0.0 Safari/537.36"}
	params, err := userAgentOverride("", version, "darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if got := params["userAgent"].(string); strings.Contains(got, "HeadlessChrome") || !strings.Contains(got, "Chrome/158.0.0.0") {
		t.Fatal(got)
	}
	metadata := params["userAgentMetadata"].(map[string]any)
	if metadata["platform"] != "macOS" || metadata["architecture"] != "arm" || metadata["bitness"] != "64" || metadata["fullVersion"] != "158.0.8315.0" {
		t.Fatal(metadata)
	}
	for _, custom := range []string{"MyBrowser/1.0", "Mozilla/5.0 (Windows NT 10.0) Chrome/100.0.0.0"} {
		params, err := userAgentOverride(custom, version, "darwin", "arm64")
		if err != nil || params["userAgent"] != custom || len(params) != 1 {
			t.Fatalf("custom UA leaked mismatched hints: %v, %v", params, err)
		}
	}
	for _, invalid := range []string{"x\r\nInjected: yes", "x\n", "x\x00", "\t", " ", strings.Repeat("x", 2049)} {
		if ValidateUserAgent(invalid) == nil {
			t.Fatalf("accepted invalid UA %q", invalid)
		}
	}
	if ValidateUserAgent(strings.Repeat("x", 2048)) != nil {
		t.Fatal("maximum valid length rejected")
	}
}

func TestConfigureUserAgentProtocol(t *testing.T) {
	e := &engine{}
	e.documents = newDocumentGuard(&e.pipe)
	peer, replies := startTestProtocol(t, &e.pipe, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.configureUserAgent(ctx, "page-session") }()
	cmd := receiveCDPCommand(t, peer)
	if cmd.Method != "Browser.getVersion" || cmd.Session != "" {
		t.Fatal(cmd)
	}
	sendCDPFrame(t, replies, map[string]any{"id": cmd.ID, "result": browserVersion{Product: "Chrome/158.1.2.3", UserAgent: "Mozilla/5.0 HeadlessChrome/158.1.2.3"}})
	cmd = receiveCDPCommand(t, peer)
	if cmd.Method != "Emulation.setUserAgentOverride" || cmd.Session != "page-session" {
		t.Fatal(cmd)
	}
	params := cmd.Params.(map[string]any)
	if params["userAgent"] != "Mozilla/5.0 Chrome/158.1.2.3" || params["userAgentMetadata"] == nil {
		t.Fatal(params)
	}
	e.documents.mu.Lock()
	unpublished := e.documents.userAgent == nil
	e.documents.mu.Unlock()
	if !unpublished {
		t.Fatal("published UA before browser acknowledged override")
	}
	sendCDPFrame(t, replies, map[string]any{"id": cmd.ID, "result": map[string]any{}})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	e.documents.mu.Lock()
	cached := e.documents.userAgent["userAgent"]
	e.documents.mu.Unlock()
	if cached != params["userAgent"] {
		t.Fatal("child-target UA was not retained")
	}
}

func TestChromiumUserAgentLive(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for installed-browser verification")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	e, err := New(Config{Executable: executable}).launch(ctx, newProxyScope())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var version browserVersion
	if err := e.pipe.call(ctx, "Browser.getVersion", "", nil, &version); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			Value struct {
				UA        string `json:"ua"`
				Webdriver bool   `json:"webdriver"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := e.pipe.call(ctx, "Runtime.evaluate", e.documents.rootSession(), map[string]any{"expression": `({ua:navigator.userAgent,webdriver:navigator.webdriver})`, "returnByValue": true}, &response); err != nil {
		t.Fatal(err)
	}
	if response.Result.Value.UA != strings.ReplaceAll(version.UserAgent, "HeadlessChrome/", "Chrome/") || !response.Result.Value.Webdriver {
		t.Fatalf("UA or automation changed incorrectly: %+v", response.Result.Value)
	}
	t.Logf("native UA: %s", version.UserAgent)
	t.Logf("final UA: %s", response.Result.Value.UA)
	e.documents.mu.Lock()
	metadata, _ := json.Marshal(e.documents.userAgent["userAgentMetadata"])
	e.documents.mu.Unlock()
	t.Logf("Client Hints: %s", metadata)
}
