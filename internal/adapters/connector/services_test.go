package connector

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/services"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type serviceRoundTrip func(*http.Request) (*http.Response, error)

func (fn serviceRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type serviceStore struct{ cc.DeviceStore }

func (serviceStore) LocalPermissions(context.Context, string) (string, map[string]string, error) {
	return "", map[string]string{}, nil
}
func testServices(t *testing.T, fn serviceRoundTrip) *Catalog {
	t.Helper()
	c, _ := New()
	c, err := c.WithBuiltins(serviceStore{}, t.TempDir(), fn, func(_ context.Context, endpoint string, _ map[string]string) error {
		if strings.Contains(endpoint, "?") {
			t.Error("private query reached review")
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
func testResponse(status int, body string) (*http.Response, error) {
	return &http.Response{Header: make(http.Header), StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func setCode(t *testing.T, c *Catalog, id, secret string) error {
	t.Helper()
	row, e := c.SetCredential(t.Context(), id, cc.CredentialInput{Fields: map[string]string{"code": secret}})
	if e == nil {
		b, _ := json.Marshal(row)
		if row.State != cc.Connected || strings.Contains(string(b), secret) || len(row.Connection.Fields) != 1 {
			t.Fatal("bad credential projection")
		}
		info, err := os.Stat(string(c.provider(id).File))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("unsafe credential file")
		}
	}
	return e
}
func testInvoke(t *testing.T, c *Catalog, id, op, args string) (string, error) {
	t.Helper()
	input := cc.Invocation{Command: op, Arguments: json.RawMessage(args), Foreground: true}
	plan, e := c.PrepareInvocation(t.Context(), id, input)
	if e != nil {
		return "", e
	}
	raw, e := c.InvokeApproved(t.Context(), id, input, plan.Digest)
	return string(raw), e
}
func TestBuiltinDriversShareAccountLock(t *testing.T) {
	c := testServices(t, nil)
	owners := make(map[*auth.Account]string)
	for id, p := range c.local.providers {
		if p.Account == nil || p.service.Account != p.Account || id == "mail" && p.mail.Account != p.Account {
			t.Errorf("%s: catalog and driver must share the credential file and lock", id)
		}
		if other, ok := owners[p.Account]; ok {
			t.Errorf("%s and %s unexpectedly share an account", id, other)
		}
		owners[p.Account] = id
	}
}

func TestReaderCredentialAndProjection(t *testing.T) {
	status := 200
	secret := "wrk-example-long"
	echo := false
	c := testServices(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://i.weread.qq.com/api/agent/gateway" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+secret {
			t.Fatal("unexpected reader request")
		}
		var obj map[string]any
		if json.NewDecoder(r.Body).Decode(&obj) != nil || obj["params"] != nil || obj["skill_version"] != "1.0.7" {
			t.Fatal("invalid gateway version or nesting")
		}
		switch obj["api_name"] {
		case "/user":
			return testResponse(status, `{"userVid":123}`)
		case "/store/search":
			if obj["context"] != "查书：长安" || obj["keyword"] != "长安" || obj["scope"] != float64(10) {
				t.Fatal("wrong context")
			}
			if echo {
				return testResponse(200, `{"unused":"`+secret+`"}`)
			}
			return testResponse(200, `{"results":[{"books":[{"searchIdx":7,"bookInfo":{"bookId":"15","title":"长安","readerLink":"https://weread.qq.com/web/reader/abc","private":"hidden"}}]}],"hasMore":1}`)
		case "/book/getprogress":
			return testResponse(200, `{"book":{"progress":1}}`)
		case "/review/list/mine":
			if obj["bookid"] != "15" || obj["bookId"] != nil {
				t.Fatal("wrong case")
			}
			return testResponse(200, `{"reviews":[]}`)
		case "/shelf/sync":
			return testResponse(200, `{"books":[{}],"albums":[{}],"mp":{"name":"文章"}}`)
		default:
			t.Fatal("unexpected endpoint")
		}
		return nil, nil
	})
	if e := setCode(t, c, "weread", secret); e != nil {
		t.Fatal(e)
	}
	file := string(c.provider("weread").File)
	before, _ := os.ReadFile(file)
	secret = "wrk-failed-replacement"
	for code, want := range map[int]error{401: cc.ErrCredentialRejected, 503: cc.ErrProviderUnreachable, 302: cc.ErrProviderUnreachable} {
		status = code
		if e := setCode(t, c, "weread", secret); !errors.Is(e, want) {
			t.Fatal(e)
		}
		after, _ := os.ReadFile(file)
		if string(after) != string(before) {
			t.Fatal("failed replacement changed connection")
		}
	}
	status = 200
	if err := setCode(t, c, "weread", secret); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ cmd, args, want string }{{"search", `{"query":"长安"}`, "readerLink"}, {"progress", `{"bookId":"15"}`, `"progress":1`}, {"thoughts", `{"bookId":"15"}`, "reviews"}, {"shelf", "{}", `"total":3`}} {
		out, e := testInvoke(t, c, "weread", tc.cmd, tc.args)
		if e != nil || !strings.Contains(out, tc.want) || strings.Contains(out, "hidden") {
			t.Fatal(tc.cmd, e, out)
		}
	}
	echo = true
	if _, e := testInvoke(t, c, "weread", "search", `{"query":"长安"}`); !errors.Is(e, cc.ErrResponseWithheld) {
		t.Fatal(e)
	}
	if _, e := c.Disconnect(t.Context(), "weread"); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(file); !os.IsNotExist(e) {
		t.Fatal("not disconnected")
	}
}

func TestParcelCacheNoRetriesOrBackground(t *testing.T) {
	const secret = "fixture-parcel-secret"
	count := 0
	c := testServices(t, func(r *http.Request) (*http.Response, error) {
		count++
		q := r.URL.Query()
		if r.URL.Host != "api.kuaidi100.com" || r.URL.Path != "/stdio/queryTrace" || q.Get("key") != secret || q.Get("responseFormat") != "json" || !r.Close {
			t.Fatal("unexpected parcel request")
		}
		switch q.Get("kuaidiNum") {
		case "ERR000":
			return nil, errors.New(r.URL.String())
		case "PAY000":
			return testResponse(200, `{"message":"余额不足"}`)
		case "MOB000":
			return testResponse(200, `{"message":"请输入收寄件人手机号码"}`)
		}
		return testResponse(200, `{"state":"在途","data":[{"context":"运输中"}]}`)
	})
	if e := setCode(t, c, "kuaidi100", secret); e != nil || count != 0 {
		t.Fatal("validation performed a paid request")
	}
	if _, e := c.PrepareInvocation(t.Context(), "kuaidi100", cc.Invocation{Command: "query_trace", Arguments: json.RawMessage(`{"kuaidiNum":"AB1234"}`)}); !errors.Is(e, cc.ErrPermissionDenied) {
		t.Fatal(e)
	}
	for range 2 {
		if out, e := testInvoke(t, c, "kuaidi100", "query_trace", `{"kuaidiNum":"AB1234"}`); e != nil || !strings.Contains(out, "在途") {
			t.Fatal(out, e)
		}
	}
	if count != 1 {
		t.Fatal("cache missed")
	}
	for num, want := range map[string]error{"ERR000": cc.ErrProviderUnreachable, "PAY000": cc.ErrParcelBalance, "MOB000": cc.ErrParcelPhone} {
		_, e := testInvoke(t, c, "kuaidi100", "query_trace", `{"kuaidiNum":"`+num+`"}`)
		if !errors.Is(e, want) || strings.Contains(e.Error(), secret) || strings.Contains(e.Error(), "https:") {
			t.Fatal("bad error projection")
		}
	}
	if count != 4 {
		t.Fatal("retried paid request")
	}
}
func TestTravelScopeAndLink(t *testing.T) {
	const secret = "travel-code-fixture"
	calls := 0
	c := testServices(t, func(r *http.Request) (*http.Response, error) {
		calls++
		var obj map[string]string
		if json.NewDecoder(r.Body).Decode(&obj) != nil || len(obj) != 2 || obj["token"] != secret || r.URL.String() != "https://wendao-skill-prod.ctrip.com/skill/query" || r.Method != "POST" {
			t.Fatal("unexpected travel request")
		}
		if obj["query"] == "上海酒店" {
			return testResponse(200, secret)
		}
		return testResponse(200, "[高铁](https://trains.ctrip.com/)")
	})
	if err := setCode(t, c, "ctrip", secret); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"查订单", "帮我订票", "上海 13812345678", "证件号 123"} {
		if _, e := testInvoke(t, c, "ctrip", "query", `{"query":"`+q+`"}`); !errors.Is(e, cc.ErrInvalidInvocation) {
			t.Fatal(e)
		}
	}
	if calls != 1 {
		t.Fatal("sent private query")
	}
	if out, e := testInvoke(t, c, "ctrip", "query", `{"query":"查高铁"}`); e != nil || !strings.Contains(out, "queriedAt") || !strings.Contains(out, "trains.ctrip.com") {
		t.Fatal(e, out)
	}
	if _, e := testInvoke(t, c, "ctrip", "query", `{"query":"上海酒店"}`); !errors.Is(e, cc.ErrResponseWithheld) {
		t.Fatal(e)
	}
}

type mockMusic struct {
	next   chan string
	reject atomic.Bool
}

func (m *mockMusic) Run(ctx context.Context, v *auth.Credential, args []string, notify func(string, string)) ([]byte, error) {
	if m.reject.Load() {
		return nil, cc.ErrCredentialRejected
	}
	if args[0] != "login" {
		return []byte(`{"success":true,"data":{"songs":[{"name":"测试","originalId":51,"encryptedId":"1234567890abcdef1234567890abcdef","visible":true},{"name":"hidden","visible":false}]}}`), nil
	}
	notify("pending", "https://music.163.com/login?key=random")
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case cmd := <-m.next:
			if cmd == "scanned" {
				notify("scanned", "")
				continue
			}
			if cmd == "expired" {
				return nil, cc.ErrProviderUnreachable
			}
			v.Session = map[string][]byte{"fixture": []byte("login-private-value")}
			return nil, nil
		}
	}
}
func TestMusicSignInLifecycle(t *testing.T) {
	c := testServices(t, nil)
	ctx := t.Context()
	const id = "netease_music"
	m := &mockMusic{next: make(chan string)}
	p := c.provider(id)
	p.service.Music = m
	entry, err := c.SetCredential(ctx, id, cc.CredentialInput{Fields: map[string]string{"appId": "test", "privateKey": "fixture-private-key"}})
	if err != nil || entry.State != cc.Disconnected || entry.Connection.Type != "sign_in" {
		t.Fatal(err)
	}
	start := func() cc.SignIn {
		v, e := c.StartSignIn(ctx, id)
		if e != nil || !v.ExpiresAt.After(time.Now()) || v.URL == "" || len(v.ID) < 32 {
			t.Fatal(e)
		}
		return v
	}
	assert := func(v cc.SignIn, want string) {
		t.Helper()
		for i := 0; i < 100; i++ {
			got, e := c.SignInStatus(ctx, id, v.ID)
			if e != nil {
				t.Fatal(e)
			}
			if got.State == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("state did not change to", want)
	}
	old := start()
	assert(old, "pending")
	v := start()
	assert(old, "expired")
	m.next <- "expired"
	assert(v, "expired")
	v = start()
	m.next <- "scanned"
	assert(v, "scanned")
	m.next <- "connected"
	assert(v, "connected")
	row, _ := c.Get(ctx, id)
	raw, _ := json.Marshal(row)
	if row.State != cc.Connected || strings.Contains(string(raw), "private") {
		t.Fatal("bad projection")
	}
	if out, e := testInvoke(t, c, id, "daily", "{}"); e != nil || strings.Contains(out, "hidden") || !strings.Contains(out, "https://music.163.com/#/song?id=51") {
		t.Fatal(out, e)
	}
	if _, err := c.Disconnect(ctx, id); err != nil {
		t.Fatal(err)
	}
	entry, _ = c.Get(ctx, id)
	if entry.State != cc.Disconnected || entry.Connection.Type != "sign_in" {
		t.Fatal("lost opening details")
	}
	m.reject.Store(true)
	if _, e := c.StartSignIn(ctx, id); !errors.Is(e, cc.ErrCredentialRejected) {
		t.Fatal(e)
	}
	entry, _ = c.Get(ctx, id)
	if entry.Connection.Type != "credential" {
		t.Fatal("did not clear rejected details")
	}
}

func TestMusicCLIOfflineBoundary(t *testing.T) {
	dir, _ := filepath.Abs("services/ncmcli")
	if _, e := os.Stat(filepath.Join(dir, "node_modules", "@music163", "ncm-cli")); e != nil {
		t.Skip("optional pinned npm package not installed")
	}
	var hits atomic.Int32
	c := testServices(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "openncm.music.163.com" || r.URL.Scheme != "https" {
			t.Error("third party request")
		}
		hits.Add(1)
		return testResponse(503, "unavailable")
	})
	p := c.provider("netease_music")
	p.service.Music = services.MusicCLI{Dir: dir, Client: p.service.HTTP, Screen: p.service.Screen}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	v := auth.Credential{AppID: "123456", Secret: base64.StdEncoding.EncodeToString(der)}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if e := p.service.VerifyMusic(ctx, v); !errors.Is(e, cc.ErrProviderUnreachable) || ctx.Err() != nil || hits.Load() == 0 {
		t.Fatalf("isolated CLI request: %v, context %v, hits %d", e, ctx.Err(), hits.Load())
	}
	t.Setenv("PATH", t.TempDir())
	in := cc.CredentialInput{Fields: map[string]string{"appId": v.AppID, "privateKey": v.Secret}}
	if _, err := c.SetCredential(ctx, "netease_music", in); !errors.Is(err, cc.ErrMusicRuntime) {
		t.Fatalf("missing Node during verification: %v", err)
	}
	v.Revision = "fixture"
	if err := p.File.Save(v); err != nil {
		t.Fatal(err)
	}
	if _, err := c.StartSignIn(ctx, "netease_music"); !errors.Is(err, cc.ErrMusicRuntime) {
		t.Fatalf("missing Node during sign-in: %v", err)
	}
}
