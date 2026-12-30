package guard

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

// Inspect both full streams before releasing any excerpt or file. Code and
// logs mention token and password names all the time, so a name alone is not
// a credential. The value must also look like a generated secret.
const cliSecretName = `(?:oauth[_-]?token|access[_-]?token|refresh[_-]?token|token|password|passwd|passphrase|api[_-]?key|authorization|cookie|secret|密钥|密码|口令)`

var CLISecretField = regexp.MustCompile(`(?i)^` + cliSecretName + `$`)
var cliSensitive = regexp.MustCompile(`-----BEGIN [^\n]*PRIVATE KEY-----|(?i:\bbearer)\s+[\w.~+/=-]{20,}|\bsk-[\w-]{16,}|\beyJ[\w-]{10,}\.[\w-]{10,}|https?://[^/\s:@]+:[^/\s@]+@`)
var cliSecretValue = regexp.MustCompile(`(?i)` + cliSecretName + `\\?["' ]*[:=：]\s*\\?["']?([\w~+=-]{20,})(?:[^\w~+=(.-]|$)`)

func cliCredential(text string) bool {
	if cliSensitive.MatchString(text) {
		return true
	}
	for _, m := range cliSecretValue.FindAllStringSubmatch(text, -1) {
		if strings.ContainsAny(m[1], "0123456789") && strings.ContainsFunc(m[1], unicode.IsLetter) {
			return true
		}
	}
	return false
}

func InspectCLI(data []byte) error {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return cc.ErrResponseWithheld
	}
	scan := connectorCredentialScan{classify: true, cli: true}
	if err := scan.text(string(data), 0, connectorNoContext); err != nil || scan.found {
		return cc.ErrResponseWithheld
	}
	return nil
}
