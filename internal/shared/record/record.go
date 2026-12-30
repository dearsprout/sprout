// Package record defines stable identifiers and errors for local records.
package record

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
)

var (
	ErrNotFound     = errors.New("record not found")
	ErrConflict     = errors.New("record conflict")
	ErrInvalid      = errors.New("invalid input")
	ErrInputPending = errors.New("new input pending")
	ErrLeaseLost    = errors.New("work lease lost")
)

func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
