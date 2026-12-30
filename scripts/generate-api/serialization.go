package main

import "github.com/dearsprout/sprout/scripts/apischema"

// The transport owns one error envelope for all endpoints. Resolve it like
// any other response so required fields and optional details remain in sync.
func wireSchema(src *apischema.Source) *schema {
	s := newSchema()
	s.resolve(src.Package.Scope().Lookup("HTTPError").Type(), "HTTPError", true)
	return s
}
