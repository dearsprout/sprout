package api

import (
	"context"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type BrowserGrantService interface {
	BrowserGrants(context.Context, string) (permissions.BrowserGrantList, error)
	RevokeBrowserGrant(context.Context, string, string, int64) error
}
