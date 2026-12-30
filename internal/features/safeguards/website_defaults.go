package safeguards

import (
	_ "embed"
	"encoding/json"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

//go:embed website-defaults/standard.json
var standardWebsiteDefaults []byte

// DefaultWebsites supplies the product's reviewed public browsing catalog.
// It never learns grants from model output or browsing history at runtime.
func DefaultWebsites() (permissions.WebsiteCatalog, error) {
	var c permissions.WebsiteCatalog
	err := json.Unmarshal(standardWebsiteDefaults, &c)
	return c, err
}
