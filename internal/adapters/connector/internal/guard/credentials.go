package guard

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	BodyLimit                     = 2 << 20
	connectorCredentialTotalLimit = 4 << 20
	connectorCredentialDepthLimit = 32
	connectorCredentialTokenLimit = 100_000
)

var (
	errConnectorCredentialInput = errors.New("connector response could not be inspected")
	gitHubCredentialShape       = regexp.MustCompile(`(^|[^A-Za-z0-9_])(?:gh[pousr]_[A-Za-z0-9]{36}|github_pat_[A-Za-z0-9]{22}_[A-Za-z0-9]{59})($|[^A-Za-z0-9_])`)
	connectorCodeLabel          = regexp.MustCompile(`(?i)(?:\b(?:verification|authentication|confirmation|security|login|sign[ -]?in|one[ -]time|device|2fa|mfa)[ -]+code\b|\b(?:otp|one[ -]time password)\b|验证码|校验码|登录码|认证码|动态口令|一次性密码)[[:space:]:=："'*\x60]*(?:(?:is\b|为|是)[[:space:]:=："'*\x60]*)?([A-Za-z0-9][A-Za-z0-9-]{2,31})`)
	connectorCodeSuffix         = regexp.MustCompile(`(?i)\b([A-Za-z0-9][A-Za-z0-9-]{2,31})[[:space:]]*(?:is[[:space:]]+(?:your[[:space:]]+)?(?:verification|authentication|security|login|one[ -]time)[ -]+code\b|(?:是|为)(?:您(?:的)?|你的)?(?:验证码|校验码|动态口令|一次性密码))`)
	connectorTokenLabel         = regexp.MustCompile(`(?i)(?:\b(?:verification|authentication|one[ -]time|password[ -]reset|magic)[ -]+token\b|一次性(?:令牌|token)|验证令牌|重置令牌)[[:space:]:=："'*\x60]*(?:(?:is\b|为|是)[[:space:]:=："'*\x60]*)?([A-Za-z0-9._~+/=-]+)`)
	connectorLinkLabel          = regexp.MustCompile(`(?i)(?:\b(?:verification|authentication|sign[ -]?in|login|password[ -]reset|magic|one[ -]time)[ -]+link\b|验证链接|认证链接|登录链接|重置密码链接|一次性链接)`)
	connectorURL                = regexp.MustCompile(`(?i)https?://[^[:space:]<>"'\x60]+`)
	connectorCodeValue          = regexp.MustCompile(`^(?:[0-9]{4,10}|[0-9]{3,4}-[0-9]{3,4}|[A-Z0-9]{4}-[A-Z0-9]{4})$`)
	connectorMixedCode          = regexp.MustCompile(`^[A-Za-z0-9]{5,12}$`)
	connectorTokenValue         = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{12,512}$`)
)

// containsConnectorSecret checks only the specified credential, before any
// response is passed to an external guard.
func ContainsSecret(body json.RawMessage, knownSecret string) (bool, error) {
	return inspectConnectorCredentials(body, knownSecret, false)
}

// detectConnectorCredential adds local recognition of explicit credential
// contexts and GitHub token forms. It does not classify arbitrary secrets.
func DetectCredential(body json.RawMessage, knownSecret string) (bool, error) {
	return inspectConnectorCredentials(body, knownSecret, true)
}

func inspectConnectorCredentials(body json.RawMessage, knownSecret string, classify bool) (bool, error) {
	if len(body) > BodyLimit || len(knownSecret) > 4096 || !utf8.Valid(body) {
		return false, errConnectorCredentialInput
	}
	scan := connectorCredentialScan{knownSecret: knownSecret, classify: classify}
	if err := scan.document(string(body), 0, connectorNoContext); err != nil {
		return false, err
	}
	return scan.found, nil
}

type connectorCredentialContext uint8

const (
	connectorNoContext connectorCredentialContext = iota
	connectorCodeContext
	connectorTokenContext
	connectorLinkContext
)

type connectorCredentialScan struct {
	knownSecret string
	classify    bool
	cli         bool // also look for labelled secrets in command output
	found       bool
	scanned     int
	tokens      int
}

func (s *connectorCredentialScan) document(document string, depth int, context connectorCredentialContext) error {
	s.scanned += len(document)
	if depth > connectorCredentialDepthLimit || s.scanned > connectorCredentialTotalLimit {
		return errConnectorCredentialInput
	}
	decoder := json.NewDecoder(strings.NewReader(document))
	decoder.UseNumber()
	if err := s.value(decoder, depth, context); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errConnectorCredentialInput
	}
	return nil
}

func (s *connectorCredentialScan) token(decoder *json.Decoder) (json.Token, error) {
	s.tokens++
	if s.tokens > connectorCredentialTokenLimit {
		return nil, errConnectorCredentialInput
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, errConnectorCredentialInput
	}
	return token, nil
}

func (s *connectorCredentialScan) value(decoder *json.Decoder, depth int, context connectorCredentialContext) error {
	if depth > connectorCredentialDepthLimit {
		return errConnectorCredentialInput
	}
	token, err := s.token(decoder)
	if err != nil {
		return err
	}
	switch token := token.(type) {
	case string:
		return s.text(token, depth, context)
	case json.Number:
		if s.classify && context == connectorCodeContext && connectorCodeValue.MatchString(string(token)) {
			s.found = true
		}
	case json.Delim:
		if token != '{' && token != '[' {
			return errConnectorCredentialInput
		}
		for decoder.More() {
			childContext := context
			if token == '{' {
				keyToken, err := s.token(decoder)
				key, ok := keyToken.(string)
				if err != nil || !ok {
					return errConnectorCredentialInput
				}
				if err := s.text(key, depth+1, connectorNoContext); err != nil {
					return err
				}
				childContext = connectorFieldContext(key)
			}
			if err := s.value(decoder, depth+1, childContext); err != nil {
				return err
			}
		}
		if _, err := s.token(decoder); err != nil {
			return err
		}
	}
	return nil
}

func (s *connectorCredentialScan) text(text string, depth int, context connectorCredentialContext) error {
	if !s.found && ((s.knownSecret != "" && strings.Contains(text, s.knownSecret)) ||
		(s.cli && cliCredential(text)) || (s.classify && connectorCredentialText(text, context))) {
		s.found = true
	}
	// MCP text can carry a serialized JSON response. Ordinary prose and code
	// snippets that merely start with a bracket stay plain text.
	trimmed := strings.TrimSpace(text)
	if len(trimmed) == 0 || !strings.ContainsRune(`[{"`, rune(trimmed[0])) || !json.Valid([]byte(trimmed)) {
		return nil
	}
	return s.document(trimmed, depth+1, context)
}

func connectorFieldContext(key string) connectorCredentialContext {
	if len(key) > 64 {
		return connectorNoContext
	}
	switch strings.Map(func(char rune) rune {
		switch char {
		case '_', '-', ' ', '.':
			return -1
		default:
			return char
		}
	}, strings.ToLower(key)) {
	case "otp", "otpcode", "totp", "2facode", "mfacode", "verificationcode",
		"authenticationcode", "confirmationcode", "logincode", "signincode", "securitycode", "devicecode",
		"smscode", "emailverificationcode", "onetimecode", "onetimepassword", "验证码", "校验码", "登录码", "认证码", "动态口令":
		return connectorCodeContext
	case "onetimetoken", "verificationtoken", "authenticationtoken", "passwordresettoken",
		"emailverificationtoken", "magictoken", "logintoken", "oobcode",
		"githubtoken", "githubaccesstoken", "githuboauthtoken", "一次性令牌", "验证令牌":
		return connectorTokenContext
	case "verificationlink", "authenticationlink", "authlink", "loginlink", "signinlink",
		"passwordresetlink", "magiclink", "onetimelink", "verificationurl", "authenticationurl",
		"passwordreseturl", "magiclinkurl", "验证链接", "认证链接", "登录链接", "一次性链接":
		return connectorLinkContext
	default:
		return connectorNoContext
	}
}

func connectorCredentialText(text string, context connectorCredentialContext) bool {
	value := strings.TrimSpace(text)
	if gitHubCredentialShape.MatchString(value) ||
		(context == connectorCodeContext && connectorIsCode(value)) ||
		(context == connectorTokenContext && connectorTokenValue.MatchString(value)) {
		return true
	}
	for _, pattern := range []*regexp.Regexp{connectorCodeLabel, connectorCodeSuffix} {
		for _, match := range pattern.FindAllStringSubmatch(value, -1) {
			if connectorIsCode(match[1]) {
				return true
			}
		}
	}
	for _, match := range connectorTokenLabel.FindAllStringSubmatch(value, -1) {
		if connectorTokenValue.MatchString(match[1]) {
			return true
		}
	}
	for _, match := range connectorURL.FindAllStringIndex(value, -1) {
		// Avoid classifying a public login or Help link just because it has
		// an authentication label. A credential must be in the URL as well.
		prefix := value[max(0, match[0]-100):match[0]]
		if connectorCredentialLink(value[match[0]:match[1]], context == connectorLinkContext || connectorLinkLabel.MatchString(prefix)) {
			return true
		}
	}
	return false
}

func connectorIsCode(value string) bool {
	if connectorCodeValue.MatchString(value) {
		return true
	}
	return connectorMixedCode.MatchString(value) && strings.ContainsAny(value, "0123456789") &&
		strings.ContainsAny(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
}

func connectorCredentialLink(raw string, explicit bool) bool {
	address, err := url.Parse(strings.TrimRight(raw, ".,;!)]}，。；）】"))
	if err != nil || address.Hostname() == "" {
		return false
	}
	path := strings.Split(strings.Trim(address.Path, "/"), "/")
	authPath := explicit
	for _, segment := range path {
		switch strings.ToLower(segment) {
		case "auth", "oauth", "oauth2", "sso", "verify", "verification", "confirm", "activate",
			"login", "signin", "sign-in", "magic-link", "reset-password", "password-reset", "recover":
			authPath = true
		}
	}
	for _, query := range []string{address.RawQuery, address.Fragment} {
		parameters, _ := url.ParseQuery(query)
		for key, values := range parameters {
			for _, value := range values {
				switch connectorFieldContext(key) {
				case connectorCodeContext:
					if connectorIsCode(value) {
						return true
					}
				case connectorTokenContext:
					if connectorTokenValue.MatchString(value) {
						return true
					}
				}
				if authPath {
					switch strings.ToLower(key) {
					case "token", "key", "access_token", "id_token":
						if connectorTokenValue.MatchString(value) {
							return true
						}
					case "code":
						if connectorIsCode(value) || connectorTokenValue.MatchString(value) {
							return true
						}
					}
				}
			}
		}
	}
	if len(path) < 2 {
		return false
	}
	// Path-only links use a final opaque token segment, such as /verify/<token>.
	switch strings.ToLower(path[len(path)-2]) {
	case "verify", "verification", "confirm", "activate", "magic-link", "reset-password", "password-reset":
		explicit = true
	}
	last := path[len(path)-1]
	return explicit && connectorTokenValue.MatchString(last) && strings.ContainsAny(last, "0123456789") &&
		strings.ContainsAny(last, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
}
