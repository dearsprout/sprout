// Package blocks contains only the compiled prompt assets.
package blocks

import (
	"embed"
)

//go:embed */*.md manifest.json
var Files embed.FS
