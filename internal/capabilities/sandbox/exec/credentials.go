package exec

import (
	"path/filepath"
	"slices"
	"strings"
)

// PrivateName identifies credentials that must be masked even after approval.
func PrivateName(name string) bool {
	name = strings.ToLower(name)
	if name == ".env" || strings.HasPrefix(name, ".env.") && name != ".env.example" && name != ".env.sample" && name != ".env.template" {
		return true
	}
	switch filepath.Ext(name) {
	case ".p8", ".p12", ".pfx", ".pem", ".key", ".mobileprovision", ".keystore", ".jks", ".ppk":
		return true
	}
	switch name {
	case "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_ecdsa_sk", "id_ed25519_sk", "id_xmss", "id_ed448":
		return true
	}
	return false
}

// LoginName accepts a single component or a path relative to the user home.
func LoginName(name string) bool {
	name = strings.ToLower(name)
	n, config := strings.CutPrefix(name, ".config/")
	if !config {
		if !strings.HasPrefix(n, ".") {
			return false
		}
		n = strings.TrimPrefix(n, ".")
	}
	return strings.HasPrefix(n, "qoder") || strings.HasPrefix(n, "antigravity") || slices.Contains(loginDirs, name)
}

var loginDirs = []string{".codex", ".claude", ".claude.json", ".gemini", ".developer-id", ".kube", ".qoder", ".antigravity", ".config/codex", ".config/claude", ".config/qoder", ".config/gemini", ".config/antigravity", ".config/op", ".config/kube", ".config/gh", ".config/gcloud", ".ssh", ".aws", ".gnupg", ".docker", ".netrc", ".npmrc", ".git-credentials"}

func LoginPaths() []string { return slices.Clone(loginDirs) }
