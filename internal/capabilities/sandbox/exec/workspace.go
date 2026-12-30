package exec

import (
	"strings"
	"unicode"
)

func (c Command) ordinaryWorkspace() bool {
	scope, _ := c.directScope()
	if scope != "workspace" {
		return false
	}
	switch c.Name {
	case "echo", "uname", "sleep":
		return true
	case "pwd", "df":
		for _, arg := range c.Args {
			if secretTarget(arg) {
				return false
			}
		}
		return true
	}
	_, files := c.workspaceFiles()
	for _, name := range files {
		if secretTarget(name) {
			return false
		}
	}
	// Recursive grep can read files not listed in argv. The lowercase -r
	// also occurs in flag groups, before a pattern or a file-valued option.
	if c.Name == "grep" {
		for _, arg := range c.Args {
			if arg == "--" {
				break
			}
			if strings.HasPrefix(arg, "-") && strings.ContainsAny(arg, "rR") {
				return false
			}
		}
	}
	return true
}

// Inspect every component, including hidden directories, backup copies and
// compound extensions. Match common separator and case variants identically.
func secretTarget(path string) bool {
	if path == "" || strings.ContainsAny(path, "*?[]{}") {
		return true
	}
	parent := ""
	for part := range strings.SplitSeq(strings.ToLower(path), "/") {
		if part == "" || part == "." {
			continue
		}
		if PrivateName(part) || LoginName(part) || parent == ".config" && LoginName(".config/"+part) {
			return true
		}
		parent = part
		words := strings.FieldsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
		for _, word := range words {
			switch word {
			case "env", "envrc", "auth", "oauth", "jwt", "creds", "kube", "docker", "key", "keys", "pem", "der", "p8", "p12", "pfx", "crt", "cert", "ca", "cer", "csr", "p7b", "p7c", "jks", "ppk", "asc", "gpg", "pgp", "ssh", "aws", "gnupg", "netrc", "npmrc", "pypirc", "kubeconfig", "htpasswd", "rsa", "dsa", "ecdsa", "ed25519":
				return true
			}
		}
		compact := strings.Join(words, "")
		for _, marker := range []string{"dotenv", "secret", "serviceaccount", "knownhosts", "sshkey", "accessid", "bearer", "credential", "shadow", "token", "password", "passwd", "passphrase", "private", "apikey", "accesskey", "authkey", "signingkey", "keychain", "keystore", "authorizedkeys", "certificate", "密钥", "秘钥", "凭据", "凭证", "口令", "密码", "令牌", "私钥", "证书"} {
			if strings.Contains(compact, marker) {
				return true
			}
		}
	}
	return false
}
