package dynamic

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	d "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	review "github.com/dearsprout/sprout/internal/security/review"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/google/jsonschema-go/jsonschema"
)

type Services struct {
	Search     web.Searcher
	Read       func(context.Context, string) (publicweb.Page, error)
	Images     ImageStore
	Generate   func(context.Context, media.ImageRequest) ([]byte, error)
	Run        agent.Entry
	Background agent.Agent
	Log        *slog.Logger
}

func failure(code string) map[string]any {
	reason := map[string]string{"limited": "请求过多，请稍后重试", "quota": "可用额度不足", "rejected": "请求被拒绝", "timeout": "请求超时", "unavailable": "服务暂不可用", "invalid": "返回内容不符合要求"}[code]
	return map[string]any{"status": "failed", "code": code, "reason": reason}
}

func classify(err error) string {
	var httpErr *llm.HTTPError
	var blocked *review.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, media.ErrImageTimeout):
		return "timeout"
	case errors.Is(err, media.ErrImageLimited):
		return "limited"
	case quota.IsExhausted(err), errors.Is(err, media.ErrImageQuota), errors.Is(err, d.ErrImageFull):
		return "quota"
	case errors.Is(err, media.ErrImageRejected), errors.As(err, &blocked) && blocked.Reason == "blocked":
		return "rejected"
	case errors.Is(err, media.ErrImageReferences):
		return "invalid"
	case errors.As(err, &httpErr):
		switch httpErr.StatusCode {
		case 429:
			return "limited"

		case 408, 504:
			return "timeout"
		case 400, 403:
			return "rejected"
		}
	}
	return "unavailable"
}

func bounded(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (s Services) Invoke(ctx context.Context, app, key string, r d.Request) (json.RawMessage, error) {
	start := time.Now()
	var opts d.Options
	if json.Unmarshal(r.Options, &opts) != nil {
		return nil, d.ErrOperationFailed
	}
	answer, err := s.perform(ctx, app, key, r, opts)
	if errors.Is(err, d.ErrOperationFailed) || errors.Is(err, quota.ErrPaused) {
		return nil, err
	}
	if err != nil {
		answer = failure(classify(err))
	}
	if answer == nil {
		answer = failure("unavailable")
	}
	if answer["status"] == nil {
		answer["status"] = "ready"
	}
	raw, err := json.Marshal(answer)
	if err != nil || len(raw) > maxCapabilityBytes {
		answer = failure("invalid")
		raw, _ = json.Marshal(answer)
	}
	if s.Log != nil {
		s.Log.InfoContext(ctx, "app capability", "kind", r.Kind, "count", 1, "duration_ms", time.Since(start).Milliseconds(), "code", answer["code"])
	}
	return raw, nil
}

func (s Services) perform(ctx context.Context, app, key string, r d.Request, o d.Options) (map[string]any, error) {
	switch r.Kind {
	case "search":
		if s.Search == nil {
			return nil, nil
		}
		limit := o.Limit
		if limit == 0 {
			limit = 5
		}
		res, err := s.Search.Search(ctx, web.Query{Query: r.Value, Limit: limit})
		if err != nil {
			return nil, err
		}
		hits := []map[string]string{}
		for _, v := range res.Results {
			if !publicweb.AllowedURL(v.URL) {
				continue
			}
			hits = append(hits, map[string]string{"title": bounded(v.Title, 512), "url": v.URL, "snippet": bounded(v.Snippet, 1536)})
			if len(hits) >= limit {
				break
			}
		}
		if len(hits) == 0 {
			return nil, nil
		}
		return map[string]any{"results": hits, "observedAt": res.RetrievedAt}, nil
	case "fetch":
		if !publicweb.AllowedURL(r.Value) {
			return failure("rejected"), nil
		}
		if s.Read == nil {
			return nil, nil
		}
		page, err := s.Read(ctx, r.Value)
		if err != nil {
			return nil, err
		}
		switch page.Status {
		case "blocked":
			return failure("rejected"), nil
		case "limited":
			return failure("limited"), nil
		case "success":
		default:
			return nil, nil
		}
		address := page.FinalURL
		if address == "" {
			address = r.Value
		}
		if !publicweb.AllowedURL(address) {
			return failure("rejected"), nil
		}
		var text strings.Builder
		for _, p := range page.Paragraphs {
			if text.Len() > 32<<10 {
				break
			}
			if text.Len() > 0 {
				text.WriteByte('\n')
			}
			text.WriteString(p.Text)
		}
		if text.Len() == 0 {
			return nil, nil
		}
		return map[string]any{"title": bounded(page.Title, 1024), "url": address, "text": bounded(text.String(), 32<<10), "observedAt": page.RetrievedAt}, nil
	case "image":
		return s.generate(ctx, app, key, r.Value, o.ReferenceImages)
	case "inference":
		return s.complete(ctx, app, r.Value, o)
	}
	return nil, d.ErrOperationFailed
}

// Guest schemas must be finite. Reference cycles can recurse without
// consuming any data and cannot be interrupted by the QuickJS deadline.
func inlineSchema(value any, depth int) bool {
	if depth > 32 {
		return false
	}
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if key == "$ref" || key == "$dynamicRef" || !inlineSchema(child, depth+1) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !inlineSchema(child, depth+1) {
				return false
			}
		}
	}
	return true
}

func schemaFor(raw json.RawMessage) (*jsonschema.Resolved, error) {
	var schema jsonschema.Schema
	var tree any
	if !d.ValidObject(raw, 8192) || json.Unmarshal(raw, &tree) != nil || !inlineSchema(tree, 0) || json.Unmarshal(raw, &schema) != nil {
		return nil, d.ErrOperationFailed
	}
	// A self-contained schema never needs a network or filesystem loader.
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return nil, d.ErrOperationFailed
	}
	return resolved, nil
}

func (s Services) complete(ctx context.Context, app, purpose string, o d.Options) (map[string]any, error) {
	validator, err := schemaFor(o.Schema)
	if err != nil {
		return nil, err
	}
	refs, err := s.references(ctx, app, o.Images)
	if err != nil {
		return nil, err
	}
	if s.Run == nil || s.Background.Model.Ref == "" {
		return nil, nil
	}
	var images []media.ModelImage
	for _, ref := range refs {
		image, _, err := media.PrepareModelImage(ref.Data)
		if err != nil {
			return nil, d.ErrOperationFailed
		}
		images = append(images, image)
	}
	payload := map[string]any{"purpose": purpose, "prompt": o.Prompt, "input": o.Input, "output_json_schema": o.Schema}
	for attempt := 0; attempt < 2; attempt++ {
		raw, _ := json.Marshal(payload)
		item := agent.Text("user", string(raw)).WithImages(images)
		a, in := observation.Blueprint(s.Background, observation.Task{Input: []agent.Item{item}})
		a.Model.MaxOutputTokens = 4096
		result, err := s.Run(ctx, &a, in, nil)
		if err != nil {
			return nil, err
		}
		if len(result.Final) != 1 {
			return failure("invalid"), nil
		}
		message := result.Final[0]
		body := strings.TrimSpace(message.Text())
		if strings.HasPrefix(body, "```") && strings.HasSuffix(body, "```") {
			_, body, _ = strings.Cut(body, "\n")
			body = strings.TrimSpace(strings.TrimSuffix(body, "```"))
		}
		var value any
		if len(body) > 32<<10 || len(message.Calls()) > 0 || json.Unmarshal([]byte(body), &value) != nil {
			payload["validation_error"] = "需要合法的 JSON，最多 32768 字节"
		} else if err = validator.Validate(value); err != nil {
			payload["validation_error"] = bounded(err.Error(), 1024)
		} else {
			return map[string]any{"data": json.RawMessage(body)}, nil
		}
	}
	return failure("invalid"), nil
}
