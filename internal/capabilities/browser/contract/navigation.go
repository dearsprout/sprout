package contract

import "context"

// NavigationPolicy checks existing grants only; it never creates an approval.
// false,nil means user consent is required. ErrBlocked means explicit denial.
type NavigationPolicy func(context.Context, string) (bool, error)

type NavigationEngine interface {
	SetNavigationPolicy(NavigationPolicy)
}

type NavigationAuthorizer interface {
	BrowserNavigationAllowed(context.Context, string, string, string, string) (bool, error)
}
