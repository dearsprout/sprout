package telemetry

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"reflect"
	"strings"
	"syscall"

	"github.com/dearsprout/sprout/internal/shared/record"
)

// At attaches a constant operation name without changing the public error.
func At(step string, err error) error {
	if err == nil {
		return nil
	}
	return &operation{err, step}
}

type operation struct {
	error
	step string
}

func (e *operation) Unwrap() error { return e.error }

func FailureAt(step string, err error) slog.Attr {
	return slog.Group("", "step", step, Failure(err))
}

// Failure only emits type names, fixed labels and numeric codes. In particular
// neither an error's message nor arbitrary fields on its wrappers are safe.
func Failure(err error) slog.Attr {
	var causes, chain, steps []string
	var attrs []slog.Attr
	var visit func(error)
	visit = func(e error) {
		if e == nil || len(chain) >= 24 || len(causes) >= 8 {
			return
		}
		kind := fmt.Sprintf("%T", e)
		chain = append(chain, kind)
		switch v := e.(type) {
		case *operation:
			steps = append(steps, v.step)
			visit(v.error)
			return
		case interface{ Unwrap() []error }:
			for _, child := range v.Unwrap() {
				visit(child)
			}
			return
		case *json.SyntaxError:
			kind = fmt.Sprintf("json_syntax_at_%d", v.Offset)
		case *json.UnmarshalTypeError:
			kind = fmt.Sprintf("json_type_at_%d", v.Offset)
		case interface{ Code() int }:
			// Other libraries use Code for unrelated domains.
			if t := reflect.TypeOf(v); t.Kind() == reflect.Pointer && t.Elem().PkgPath() == "modernc.org/sqlite" {
				code := v.Code()
				kind = fmt.Sprintf("sqlite_%d_%d", code&255, code)
				attrs = append(attrs, slog.Int("sqlite_primary", code&255), slog.Int("sqlite_extended", code))
			}
		case interface{ HTTPStatus() int }:
			if status := v.HTTPStatus(); status >= 100 && status <= 599 {
				kind = fmt.Sprintf("http_%d", status)
				attrs = append(attrs, slog.Int("http_status", status))
			}
		case syscall.Errno:
			switch {
			case errors.Is(v, fs.ErrPermission):
				kind = "permission_denied"
			case errors.Is(v, fs.ErrNotExist):
				kind = "not_found"
			default:
				kind = fmt.Sprintf("errno_%d", uint64(v))
			}
		default:
			switch e {
			case record.ErrInputPending:
				kind = "input_pending"
			case record.ErrLeaseLost:
				kind = "lease_lost"
			case record.ErrConflict:
				kind = "conflict"
			case record.ErrNotFound:
				kind = "record_not_found"
			case record.ErrInvalid:
				kind = "invalid_input"
			case context.DeadlineExceeded:
				kind = "timeout"
			case context.Canceled:
				kind = "cancelled"
			case fs.ErrNotExist:
				kind = "not_found"
			case fs.ErrPermission:
				kind = "permission_denied"
			case fs.ErrInvalid:
				kind = "invalid_argument"
			case sql.ErrNoRows:
				kind = "no_rows"
			case sql.ErrTxDone:
				kind = "transaction_closed"
			case sql.ErrConnDone:
				kind = "connection_closed"
			case driver.ErrBadConn:
				kind = "bad_connection"
			case io.EOF:
				kind = "eof"
			case io.ErrUnexpectedEOF:
				kind = "unexpected_eof"
			}
		}
		if wrapped, ok := e.(interface{ Unwrap() error }); ok {
			if child := wrapped.Unwrap(); child != nil {
				if kind != chain[len(chain)-1] {
					causes = append(causes, kind)
				}
				visit(child)
				return
			}
		}
		causes = append(causes, kind)
	}
	visit(err)
	attrs = append(attrs, slog.String("error_type", fmt.Sprintf("%T", err)), slog.String("causes", strings.Join(causes, ",")))
	if len(chain) > 1 {
		attrs = append(attrs, slog.String("error_chain", strings.Join(chain, ",")))
	}
	if len(steps) > 0 {
		attrs = append(attrs, slog.String("operation", strings.Join(steps, ".")))
	}
	return slog.GroupAttrs("", attrs...)
}
