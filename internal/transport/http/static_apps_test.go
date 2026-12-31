package http

import (
	"crypto/sha256"
	"encoding/base64"
	"html"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/features/apps"
)

func TestStaticAppInsets(t *testing.T) {
	page, err := apps.BuildStaticHTML(t.Context(), "test", "测试", `<!doctype html><html lang="zh-CN"><head></head><body></body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	new(appRoutes).renderStaticApp(w, httptest.NewRequest("GET", "/preview?embed=1", nil), page, "#dcc5f2")
	shell := w.Body.String()
	_, srcdoc, _ := strings.Cut(shell, `srcdoc="`)
	srcdoc, _, _ = strings.Cut(srcdoc, `"`)
	inner := html.UnescapeString(srcdoc)
	script := func(doc string) string {
		_, body, _ := strings.Cut(doc, "<script>")
		body, _, _ = strings.Cut(body, "</script>")
		sum := sha256.Sum256([]byte(body))
		hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		if body == "" || !strings.Contains(w.Header().Get("Content-Security-Policy"), hash) ||
			(doc == inner && !strings.Contains(inner, hash)) {
			t.Fatalf("missing script or CSP hash %s", hash)
		}
		return body
	}
	relay, child := script(shell), script(inner)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node required to execute static preview scripts")
	}
	cmd := exec.CommandContext(t.Context(), node, "-e", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const reported = [];
const host = {postMessage: data => reported.push(data)}, style = {};
const shell = {postMessage: data => relay({source: contentWindow, data})};
const root = {dataset: {}, style: {removeProperty(k){delete style[k]},setProperty(k, v, priority) { style[k] = [v, priority]; }}};
let receive, relay;
vm.runInNewContext(process.argv[2], {
  parent: shell, document: {documentElement: root,body:{},currentScript:{dataset:{}}},
  getComputedStyle: element => ({backgroundColor: element === root ? "rgba(0, 0, 0, 0)" : "rgb(1, 2, 3)"}), matchMedia: () => ({addEventListener() {}}),
  addEventListener: (type, fn) => { if (type === "message") receive = fn; }
});
const contentWindow = {postMessage: data => receive({source: shell, data})};
vm.runInNewContext(process.argv[1], {
  parent: host, document: {querySelector: () => ({contentWindow})},
  addEventListener: (type, fn) => { if (type === "message") relay = fn; }
});
const insets = (top, bottom) => ({type: "sprout.app.insets", top, bottom});
receive({source: host, data: insets(1, 2)});
relay({source: shell, data: insets(1, 2)});
relay({source: shell, data: {type: "sprout.app.background", color: "red"}});
assert.deepEqual(reported, []);
for (const value of [NaN, Infinity, "10", null, undefined]) {
  relay({source: host, data: insets(value, 2)});
  relay({source: host, data: insets(1, value)});
}
assert.equal(style['--sprout-accent'][0], '#dcc5f2');
assert.equal(style['--sprout-on-accent'][0], '#000');
assert.equal(style['padding-top'], undefined);
relay({source: host, data: {type: "sprout.app.theme", theme: "dark"}});
assert.equal(style['--sprout-accent'][0], '#9657d7');
assert.equal(JSON.stringify(reported), '[{"type":"sprout.app.background","color":"rgb(1, 2, 3)"}]');
assert.equal(style['--sprout-on-accent'][0], '#000');
relay({source:host,data:{type:"sprout.app.theme",theme:"light",accent:"#225588"}});
assert.equal(style['--sprout-on-accent'][0], '#fff');
relay({source:host,data:{type:"sprout.app.theme",theme:"dark",accent:"#000000"}});
assert.equal(style['--sprout-accent'][0], '#ffffff');
assert.equal(style['--sprout-on-accent'][0], '#000');
relay({source:host,data:{type:"sprout.app.theme",theme:"dark",accent:""}});
assert.equal(style['--sprout-accent'],undefined);
for (const [hasTabBar, offset] of [[true, "10px"], [false, "-14px"], [true, "10px"], [undefined, "-14px"], ["true", "-14px"]]) {
  relay({source: host, data: {...insets(91, 34), hasTabBar}});
  assert.equal(style["--sprout-dock-offset"][0], offset);
  assert.equal(style["--sprout-safe-bottom"][0], "34px");
}
for (const [top, bottom, t, b] of [[63.5, 21, "63.5px", "21px"], [-1, 550, "0px", "400px"]]) {
  relay({source: host, data: insets(top, bottom)});
  assert.equal(style["--sprout-safe-top"][0], t);
  assert.equal(style["--sprout-safe-bottom"][0], b);
  assert.deepEqual(style["padding-top"], [t, "important"]);
  assert.deepEqual(style["padding-bottom"], [b, "important"]);
  assert.equal(root.dataset.theme, "dark");
}`, relay, child)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("static preview scripts: %v\n%s", err, out)
	}
}
