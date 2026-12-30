// Package model adapts OpenAI-compatible chat and Responses endpoints.
package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

const maxResponse = 8 << 20

type Config struct {
	CacheControl     bool
	Specs            []llm.ModelSpec
	Endpoint         string
	APIKey           string
	Model            string
	Models           []string
	ImageInputModels []string
}

func (c Config) AcceptsImages(model string) bool {
	return model != "" && c.Endpoint != "" && slices.Contains(c.ImageInputModels, model)
}

func (c Config) ModelIDs() []string {
	models := make([]string, 0, len(c.Models)+1)
	for _, id := range append([]string{c.Model}, c.Models...) {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(models, id) {
			models = append(models, id)
		}
	}
	return models
}

func (c Config) ResolveModel(id string) (string, error) {
	models := c.ModelIDs()
	if len(models) == 0 {
		return "", errors.New("no model is configured")
	}
	if id == "" || id == "default" && !slices.Contains(models, id) {
		return models[0], nil
	}
	if !slices.Contains(models, id) {
		return "", errors.New("requested model is not configured")
	}
	return id, nil
}

type Client struct {
	config Config
	http   *http.Client
}

func New(config Config) *Client {
	return NewWithTransport(config, nil)
}

func NewWithTransport(config Config, transport http.RoundTripper) *Client {
	return &Client{
		config: config,
		http: &http.Client{
			// Role timeouts reach 10m; their context must expire first.
			Timeout:   11 * time.Minute,
			Transport: transport,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *Client) endpoint() (*url.URL, bool, error) {
	u, err := url.Parse(strings.TrimSpace(c.config.Endpoint))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") {
		return nil, false, errors.New("model endpoint must be an absolute HTTP(S) URL")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(u.Path, "/responses") {
		return u, true, nil
	}
	if !strings.HasSuffix(u.Path, "/chat/completions") {
		u.Path += "/chat/completions"
		u.RawPath = ""
	}
	return u, false, nil
}

func (c *Client) post(ctx context.Context, endpoint *url.URL, body any) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode model request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("could not create model request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	if c.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &llm.ProviderError{Label: "model endpoint connection failed"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{meter(ctx, resp.Body, nil), resp.Body}
		return nil, httpFailure(resp, c.config.APIKey)
	}
	return resp, nil
}

func retryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		// Preserve an excessive wait for the retry policy, even on overflow.
		const longest = time.Duration(1<<63 - 1)
		if seconds > uint64(longest/time.Second) {
			return longest
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

func (c *Client) Complete(ctx context.Context, request llm.Request, emit llm.StreamSink) (llm.Response, error) {
	if err := validateModelImages(request.Messages); err != nil {
		return llm.Response{}, err
	}
	model, err := c.config.ResolveModel(request.Model)
	if err != nil {
		return llm.Response{}, err
	}
	endpoint, responses, err := c.endpoint()
	if err != nil {
		return llm.Response{}, err
	}
	if !request.Thinking.Valid() {
		return llm.Response{}, errors.New("invalid thinking mode")
	}
	if responses && request.Thinking != "" && request.Thinking != llm.ThinkingDefault {
		return llm.Response{}, errors.New("explicit thinking mode requires a Chat Completions endpoint")
	}
	declared := request.Tools
	request, restore, err := encodeToolNames(request)
	if err != nil {
		return llm.Response{}, err
	}
	var body any
	if responses {
		body = responsesRequest(request, model)
	} else {
		body = c.config.chatRequest(request, model)
	}
	resp, err := c.post(ctx, endpoint, body)
	if err != nil {
		return llm.Response{}, err
	}
	defer resp.Body.Close()
	stream := strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream")
	reader := meter(ctx, resp.Body, declared)
	var result llm.Response
	switch {
	case stream && responses:
		result, err = readResponsesStream(reader, emit)
	case stream:
		result, err = readChatStream(reader, emit)
	case responses:
		result, err = decodeResponses(reader)
	default:
		result, err = decodeChat(reader)
	}
	requestID := safeRequestID(resp.Header.Get("X-Request-ID"))
	if err != nil {
		var protocol *llm.ProtocolError
		if errors.As(err, &protocol) {
			protocol.RequestID = requestID
		}
		return llm.Response{Usage: result.Usage}, err
	}
	if r, ok := reader.(*progressReader); ok && !stream {
		for _, p := range result.Message.Parts {
			switch p.Type {
			case "reasoning":
				r.text(p.Text, "")
			case "text":
				r.text("", p.Text)
			case "tool_call":
				r.arguments(p.ToolCall.Name, p.ToolCall.Arguments)
			}
		}
	}
	result.RequestID = requestID
	if result.Model == "" {
		result.Model = model
	}
	if err := restore(&result.Message); err != nil {
		return llm.Response{}, err
	}
	if emit != nil {
		for i, p := range result.Message.Parts {
			switch {
			case p.ToolCall != nil:
				err = emit(llm.StreamEvent{Kind: llm.ToolCallStarted, ItemID: p.ToolCall.ID, Name: p.ToolCall.Name})
			case !stream && p.Type == "text":
				id := fmt.Sprintf("output:%d", i)
				err = emit(llm.StreamEvent{Kind: llm.TextDelta, ItemID: id, Text: p.Text})
				if err == nil {
					err = emit(llm.StreamEvent{Kind: llm.ItemCompleted, ItemID: id})
				}
			}
			if err != nil {
				return llm.Response{}, err
			}
		}
	}
	return result, nil
}

func decode(reader io.Reader, out any) error {
	body, err := io.ReadAll(io.LimitReader(reader, maxResponse+1))
	if err != nil {
		return fmt.Errorf("read model response: %w", err)
	}
	if len(body) > maxResponse {
		return errors.New("model response limit exceeded")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &llm.ProtocolError{Kind: llm.MalformedResponse, CallIndex: -1}
	}
	return nil
}

// Each protocol checks its own completion marker on clean EOF.
func readSSE(reader io.Reader, handle func([]byte) (bool, error)) error {
	limited := &io.LimitedReader{R: reader, N: maxResponse + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 32<<10), 2<<20)
	var data []byte
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			if len(data) == 0 {
				continue
			}
			done, err := handle(data)
			if err != nil || done {
				return err
			}
			data = nil
			continue
		}
		value, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		value, _ = bytes.CutPrefix(value, []byte(" "))
		if len(data) > 0 {
			data = append(data, '\n')
		}
		data = append(data, value...)
		if len(data) > 2<<20 {
			return errors.New("model stream event limit exceeded")
		}
	}
	if err := scanner.Err(); err != nil {
		// A caller ending an in-flight stream is not a broken provider frame.
		// Keep the same cancellation contract as a timeout before the headers.
		if errors.Is(err, context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		if errors.Is(err, context.Canceled) {
			return context.Canceled
		}
		return &llm.ProtocolError{Kind: llm.IncompleteStream, CallIndex: -1, Cause: err}
	}
	if limited.N == 0 {
		return &llm.ProtocolError{Kind: llm.IncompleteStream, CallIndex: -1}
	}
	if len(data) > 0 {
		done, err := handle(data)
		if err != nil || done {
			return err
		}
	}
	return nil
}

func safeFinishReason(value string) string {
	switch value {
	case "", "stop", "tool_calls", "function_call", "length", "content_filter":
		return value
	default:
		return "unknown"
	}
}

func safeRequestID(value string) string {
	if len(value) > 128 {
		return ""
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return ""
		}
	}
	return value
}
