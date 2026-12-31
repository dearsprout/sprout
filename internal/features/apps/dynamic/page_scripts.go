package dynamic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tetratelabs/wazero/api"
	"golang.org/x/net/html"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/quickjs"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// QuickJS-ng JS_EVAL_TYPE_MODULE and JS_EVAL_FLAG_COMPILE_ONLY. No page
// script is evaluated, including when a module has top-level await.
const (
	jsModule      = 1
	jsCompileOnly = 1 << 5
)

// ValidatePageScripts numbers script elements in document order. Coordinates
// start at 1 in the script body, including a leading newline after the tag.
func ValidatePageScripts(ctx context.Context, page string) error {
	z := html.NewTokenizer(strings.NewReader(page))
	var index int
	type inlineScript struct {
		index      int
		kind, body string
	}
	var scripts []inlineScript
	for {
		token := z.Next()
		if token == html.ErrorToken {
			if z.Err() != io.EOF {
				return z.Err()
			}
			break
		}
		if token != html.StartTagToken && token != html.SelfClosingTagToken {
			continue
		}
		tag := z.Token()
		if tag.Data != "script" {
			continue
		}
		index++
		kind := scriptType(tag.Attr)
		if kind == "" {
			continue
		}
		body := ""
		if z.Next() == html.TextToken {
			body = string(z.Text())
		}
		if body != "" || kind == "importmap" {
			scripts = append(scripts, inlineScript{index, kind, body})
		}
	}
	if len(scripts) == 0 {
		return nil
	}
	return withWorker(ctx, func(ctx context.Context, w *quickjs.Worker) error {
		for _, script := range scripts {
			var err error
			if script.kind == "importmap" {
				err = checkImportMap(script.body)
			} else {
				flags := uint64(jsCompileOnly)
				if script.kind == "module" {
					flags |= jsModule
				}
				_, err = w.Eval(ctx, script.body, flags, 0, compilationError)
			}
			if err != nil {
				return fmt.Errorf("%w: script #%d (%s) %w", recorderr.ErrInvalid, script.index, script.kind, err)
			}
		}
		return nil
	})
}

func scriptType(attrs []html.Attribute) string {
	var kind, language string
	var typed bool
	for _, attr := range attrs {
		switch attr.Key {
		case "src":
			return ""
		case "type":
			if !typed {
				kind, typed = attr.Val, true
			}
		case "language":
			language = attr.Val
		}
	}
	if !typed && language != "" {
		kind = "text/" + language
	}
	switch kind = strings.ToLower(strings.TrimSpace(kind)); kind {
	case "module", "importmap":
		return kind
	case "", "text/javascript", "application/javascript", "application/ecmascript", "text/ecmascript",
		"application/x-ecmascript", "application/x-javascript", "text/x-ecmascript", "text/x-javascript",
		"text/javascript1.0", "text/javascript1.1", "text/javascript1.2", "text/javascript1.3", "text/javascript1.4",
		"text/javascript1.5", "text/jscript", "text/livescript":
		return "classic"
	}
	return ""
}

func checkImportMap(body string) error {
	var raw json.RawMessage
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		var syntax *json.SyntaxError
		if !errors.As(err, &syntax) {
			return err
		}
		before := body[:max(0, syntax.Offset-1)]
		line := strings.Count(before, "\n") + 1
		column := utf8.RuneCountInString(before[strings.LastIndexByte(before, '\n')+1:]) + 1
		return fmt.Errorf("line %d, column %d: %s", line, column, syntax)
	}
	return nil
}

var awaitExpression = regexp.MustCompile(`\bawait\s+[a-zA-Z_$0-9]`)

func compilationError(ctx context.Context, module api.Module, jsContext uint64, source string, flags uint64) error {
	exception, err := quickjs.Value(ctx, module, "JS_HasException", jsContext)
	if err != nil || uint32(exception) == 0 {
		return err
	}
	ex, err := quickjs.Value(ctx, module, "JS_GetException", jsContext)
	if err != nil {
		return err
	}
	raw, err := quickjs.GuestString(ctx, module, jsContext, ex, 272<<10)
	if err != nil {
		return err
	}
	message := string(raw)
	// QuickJS resolves static imports after parsing the whole module. The
	// embedded sandbox has no loader. Resolution isn't a page syntax error.
	if flags&jsModule != 0 && strings.HasPrefix(message, "ReferenceError: could not load module '") && strings.HasSuffix(message, "': this sandbox has no module loader") {
		return nil
	}
	key, err := quickjs.Value(ctx, module, "malloc", 6)
	if err != nil || key == 0 || !module.Memory().WriteString(uint32(key), "stack\x00") {
		return errors.Join(errors.New("read script diagnostics"), err)
	}
	stack, err := quickjs.Value(ctx, module, "JS_GetPropertyStr", jsContext, ex, key)
	if err != nil {
		return err
	}
	trace, err := quickjs.GuestString(ctx, module, jsContext, stack, 272<<10)
	if err != nil {
		return err
	}
	var line, column int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(trace)), "at <input>:%d:%d", &line, &column); err != nil {
		line, column = 1, 1
	}
	// In classic code QuickJS parses await as an identifier, then reports
	// a missing semicolon with the enclosing function's starting column.
	if message == "SyntaxError: expecting ';'" {
		lines := strings.Split(source, "\n")
		if line > 0 && line <= len(lines) {
			if loc := awaitExpression.FindStringIndex(lines[line-1]); loc != nil {
				column = utf8.RuneCountInString(lines[line-1][:loc[0]]) + 1
				message = "SyntaxError: await requires an async function or module top level"
			}
		}
	}
	return fmt.Errorf("line %d, column %d: %.256s", line, column, message)
}
