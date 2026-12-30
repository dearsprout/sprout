// Package tools declares search and text reading of public web pages.
package tools

import (
	"context"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

type Tools struct {
	*assistantdata.Registration
	PublicReader func(context.Context, string) (publicwebcontract.Page, error)
	Search       webcap.Searcher
	Store        any
}
