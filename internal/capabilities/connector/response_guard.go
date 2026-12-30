package connector

import (
	"errors"
)

var (
	ErrResponsePolicyUnavailable = errors.New("connector response protection is unavailable")
	ErrResponseWithheld          = errors.New("connector result withheld by response protection")
)
