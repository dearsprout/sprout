// Package extensions embeds the default search definitions in the executable.
package extensions

import "embed"

//go:embed search-sources/*.yaml
var SearchSources embed.FS
