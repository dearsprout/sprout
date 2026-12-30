package guard

import (
	"errors"
	"testing"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestCLISecretInspection(t *testing.T) {
	for _, raw := range []string{`{"access_token":"example0synthetic0value"}`, `{"note":"{\"api_key\":\"example0synthetic0value\"}"}`, `{"note":"password\u003dexample0synthetic0value"}`, "https://test:secret@example.org/", "sk-examplesynthetic", "Authorization: Bearer example-synthetic-value"} {
		if !errors.Is(InspectCLI([]byte(raw)), cc.ErrResponseWithheld) {
			t.Errorf("released %s", raw)
		}
	}
	// Ordinary code, reviews and logs that only mention these names.
	for _, raw := range []string{`{"token":""}`, "+  token: string,", "password = os.Getenv(\"SAMPLE_PASSWORD\")", "secret: ${{ secrets.DEPLOY_KEY_2 }}", "token := loadTokenFromCacheV2(ctx)", "Bearer tokens expire", "fix: reset password: email link"} {
		if err := InspectCLI([]byte(raw)); err != nil {
			t.Errorf("withheld %s", raw)
		}
	}
}
