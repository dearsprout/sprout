package contract

import (
	"context"
	_ "embed"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
)

// AppCSS is shared byte-for-byte with the Web and native client bundles.
//
//go:embed sprout-app.css
var AppCSS string

func StyleTag() string { return "<style data-sprout-app>" + AppCSS + "</style>" }

//go:embed sprout-app.js
var AppTheme string

type Appearance interface {
	Avatar(context.Context) (identitydata.AvatarState, error)
}
