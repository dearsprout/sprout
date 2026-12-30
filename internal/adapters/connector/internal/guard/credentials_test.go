package guard

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDetectConnectorCredential(t *testing.T) {
	const secret = "fixture-/GitHub+Known"
	classic := "ghp_" + strings.Repeat("A7", 18)
	fineGrained := "github_pat_" + strings.Repeat("A7", 11) + "_" + strings.Repeat("t9", 29) + "q"
	nestedOTP := credentialJSON(t, map[string]any{
		"content": []any{
			map[string]string{"type": "text", "text": `{"message":"您的验证码是：702619"}`},
		},
	})
	nestedSecret := credentialJSON(t, map[string]string{
		"text": `{"authorization":"Bearer \u0066ixture-\/GitHub\u002bKnown"}`,
	})
	tests := []struct {
		name string
		body json.RawMessage
		want bool
	}{
		{"English verification code", json.RawMessage(`{"text":"Your verification code is **042938**."}`), true},
		{"English suffix", json.RawMessage(`{"text":"042938 is your verification code."}`), true},
		{"Chinese verification code", json.RawMessage(`{"text":"验证码为：739249，有效期 5 分钟。"}`), true},
		{"Chinese suffix", json.RawMessage(`{"text":"739249 是您的验证码。"}`), true},
		{"named numeric code", json.RawMessage(`{"verification_code":583521}`), true},
		{"named quoted code", credentialJSON(t, map[string]string{"verification_code": `"083521"`}), true},
		{"GitHub device code", json.RawMessage(`{"summary":"Device code: WJHA-TYBR."}`), true},
		{"one-time token", json.RawMessage(`{"text":"一次性令牌：u5X3Yv1PaZ0Te3"}`), true},
		{"authentication link query", json.RawMessage(`{"text":"Authentication link: https://fixture.invalid/verify?token=u5X3Yv1PaZ0Te3"}`), true},
		{"authentication link path", json.RawMessage(`{"verification_link":"https://fixture.invalid/verify/u5X3Yv1PaZ0Te3"}`), true},
		{"self-describing link", json.RawMessage(`{"text":"https://fixture.invalid/router?verification_token=u5X3Yv1PaZ0Te3"}`), true},
		{"MCP nested text", nestedOTP, true},
		{"MCP nested escaped exact secret", nestedSecret, true},
		{"escaped exact secret in key", json.RawMessage(`{"\u0066ixture-\/GitHub\u002bKnown":"field name"}`), true},
		{"GitHub classic form", credentialJSON(t, map[string]string{"text": "found " + classic}), true},
		{"GitHub fine-grained form", credentialJSON(t, map[string]string{"key": fineGrained}), true},
		{"ordinary issue and SHA", json.RawMessage(`{"number":123456,"code":200,"sha":"29b320c80a0e19650426fc5fee0ec22596bcee34","html_url":"https://fixture.invalid/org/repo/issues/123456"}`), false},
		{"code examples and placeholders", json.RawMessage(`{"text":"Use git diff ABC123. Sample: Authorization: Bearer YOUR_GITHUB_TOKEN; ghp_REPLACE_ME. A sample verification code is needed."}`), false},
		{"examples resembling JSON", json.RawMessage(`{"text":"[example] {number: 123456}"}`), false},
		{"public sign-in and docs links", json.RawMessage(`{"login_link":"https://fixture.invalid/login","text":"https://fixture.invalid/docs/oauth/GetAccessToken"}`), false},
		{"same shape embedded in identifier", credentialJSON(t, map[string]string{"file": "summary_" + classic + "_fixture"}), false},
		{"case difference in known secret", json.RawMessage(`{"text":"fixture-/Github+Known"}`), false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := DetectCredential(test.body, secret)
			if err != nil || got != test.want {
				t.Fatalf("credential match = %t, error = %v; want %t", got, err, test.want)
			}
		})
	}
}

func TestContainsConnectorSecretOnlyMatchesExactSecret(t *testing.T) {
	const secret = "fixture-/GitHub+Known"
	body := json.RawMessage(`{"content":[{"type":"text","text":"{\"key\":\"Bearer \\u0066ixture-\\/GitHub\\u002bKnown\"}"}]}`)
	if found, err := ContainsSecret(body, secret); !found || err != nil {
		t.Fatalf("known credential match = %t, error = %v", found, err)
	}
	body = json.RawMessage(`{"body":"Verification code: 483623","body":"Bearer fixture-/GitHub+Known","body":"ordinary"}`)
	if found, err := ContainsSecret(body, secret); !found || err != nil {
		t.Fatalf("duplicate field credential match = %t, error = %v", found, err)
	}
	body = json.RawMessage(`{"verification_code":"120321","body":"fixture-/GitHub+Knownx"}`)
	if found, err := ContainsSecret(body, "fixture-/GitHub+Other"); found || err != nil {
		t.Fatalf("known-only detector match = %t, error = %v", found, err)
	}
}

func TestConnectorCredentialInspectionBounds(t *testing.T) {
	tooDeep := strings.Repeat("[", connectorCredentialDepthLimit+1) + "0" + strings.Repeat("]", connectorCredentialDepthLimit+1)
	largeText := strings.Repeat("a", BodyLimit-512)
	nestedDocument := credentialJSON(t, map[string]string{"text": largeText})
	nestedDocument = credentialJSON(t, map[string]string{"text": string(nestedDocument)})
	nestedDocument = credentialJSON(t, map[string]string{"text": string(nestedDocument)})
	tests := map[string]json.RawMessage{
		"invalid JSON":      json.RawMessage(`{"fixture-/GitHub+Known":`),
		"invalid UTF-8":     {'"', 0x80, '"'},
		"trailing value":    json.RawMessage(`{"ordinary":true} {"unexpected":0}`),
		"too deep":          json.RawMessage(tooDeep),
		"nested too deep":   credentialJSON(t, map[string]string{"text": tooDeep}),
		"body too large":    json.RawMessage(`"` + strings.Repeat("a", BodyLimit) + `"`),
		"aggregate too big": nestedDocument,
		"too many tokens":   json.RawMessage("[" + strings.Repeat("0,", connectorCredentialTokenLimit) + "0]"),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			for _, inspect := range []func(json.RawMessage, string) (bool, error){
				ContainsSecret, DetectCredential,
			} {
				if found, err := inspect(body, "fixture-/GitHub+Known"); found || err != errConnectorCredentialInput {
					t.Fatalf("invalid input match = %t, error = %v", found, err)
				}
			}
		})
	}
}

func credentialJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal("could not encode synthetic credential fixture")
	}
	return data
}
