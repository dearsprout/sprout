// Package api defines the public values of the workspace feature.
package api

import (
	source "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
)

func Code(err error) string { return source.Code(err) }

type Entry = source.Entry

var ErrInvalid = source.ErrInvalid
var ErrTooLarge = source.ErrTooLarge
var ErrUnsupported = source.ErrUnsupported

const MaxBatch = source.MaxBatch
const MaxFileBytes = source.MaxFileBytes
const MaxReadBytes = source.MaxReadBytes

func Normalize(p string) (string, error) { return source.Normalize(p) }

type Query = source.Query
type ReadRequest = source.ReadRequest
type ReadResult = source.ReadResult
type Service = source.Service
type SubscribeRequest = source.SubscribeRequest
type WriteRequest = source.WriteRequest
