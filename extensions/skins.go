package extensions

import "embed"

// The schema keeps the directory embeddable even with no built-in packages.
//
//go:embed skins
var Skins embed.FS

//go:embed skins/schema.json
var SkinSchema []byte
