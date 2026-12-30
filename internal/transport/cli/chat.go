package cli

import (
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("Sprout API returned HTTP %d: %s", e.status, e.message)
}
func (e *apiError) Unwrap() error {
	if e.status == 401 || e.status == 403 || e.status == 409 {
		return exit(4, errors.New(e.message))
	}
	return nil
}

type localClient struct {
	address string
	http    *http.Client
}

func newLocalClient(address string) (*localClient, error) {
	if err := validateLocalAddress(address); err != nil {
		return nil, err
	}
	return &localClient{
		address: address,
		http: &http.Client{
			Transport: &http.Transport{},
			Timeout:   12 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (c *localClient) request(ctx context.Context, method, path string, payload, result any) error {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.address+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		var details struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&details) == nil && details.Error != "" {
			return &apiError{res.StatusCode, terminalText(details.Error)}
		}
		return &apiError{res.StatusCode, "request failed"}
	}
	const maxResponse = 32 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(data) > maxResponse {
		return errors.New("Sprout API response exceeded the size limit")
	}
	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("decode Sprout API response: %w", err)
	}
	return nil
}

func sessionPath(session string) string { return "/api/v1/sessions/" + url.PathEscape(session) }

func terminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func (c *localClient) history(ctx context.Context, session string, out io.Writer) error {
	var messages []chatdata.Message
	if err := c.request(ctx, http.MethodGet, sessionPath(session)+"/messages?limit=40", nil, &messages); err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(messages)
}

func (c *localClient) chat(ctx context.Context, session, text string, out io.Writer, stream, jsonOutput bool, target string) error {
	id := recorderr.NewID()
	var work workdata.Work
	if err := c.request(ctx, http.MethodPost, sessionPath(session)+"/messages", map[string]string{"id": id, "text": text, "targetWorkId": target}, &work); err != nil {
		return fmt.Errorf("submit work %s: %w", id, err)
	}
	if (target == "" && work.ID != id) || (target != "" && work.ID != target) {
		return errors.New("Sprout returned a different work ID")
	}

	return c.awaitReplyOptions(ctx, session, work, out, stream, jsonOutput)
}

// The conversation event stream owns reply delivery and terminal receipts.
// No raw work HTTP endpoint or activity-feed fallback is needed by the CLI.
func (c *localClient) awaitReply(ctx context.Context, session string, work workdata.Work, out io.Writer) error {
	return c.awaitReplyOptions(ctx, session, work, out, false, false)
}
func (c *localClient) awaitReplyOptions(ctx context.Context, session string, work workdata.Work, out io.Writer, stream, jsonOutput bool) error {
	var after int64
	var parts []string
	for {
		switch work.State {
		case "completed":
			if stream && (jsonOutput || len(parts) > 0) {
				return nil
			}
			if jsonOutput {
				return json.NewEncoder(out).Encode(map[string]any{"workId": work.ID, "state": work.State, "text": work.Result})
			}
			_, err := fmt.Fprintln(out, terminalText(work.Result))
			return err
		case "failed":
			return fmt.Errorf("work %s failed: %s", work.ID, terminalText(work.Error))
		case "cancelled":
			return fmt.Errorf("work %s was cancelled: %s", work.ID, terminalText(work.Result))
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("stopped waiting for work %s: %w", work.ID, err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.address+sessionPath(session)+"/events", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Last-Event-ID", strconv.FormatInt(after, 10))
		response, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("read conversation events: %w", err)
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			return fmt.Errorf("conversation events returned HTTP %d", response.StatusCode)
		}
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(make([]byte, 64<<10), 32<<20)
		ended := false
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var event chatdata.Event
			if err = json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &event); err != nil {
				response.Body.Close()
				return fmt.Errorf("decode conversation event: %w", err)
			}
			if event.Seq <= after {
				continue
			}
			after = event.Seq
			if event.WorkID != work.ID {
				continue
			}
			if stream && jsonOutput {
				if err = json.NewEncoder(out).Encode(event); err != nil {
					response.Body.Close()
					return err
				}
			}
			if event.Type == "message.created" {
				var msg chatdata.Message
				if err := json.Unmarshal(event.Data, &msg); err != nil {
					response.Body.Close()
					return err
				}
				if msg.Role != "assistant" || msg.Deleted {
					continue
				}
				parts = append(parts, msg.Text)
				if stream && !jsonOutput {
					if _, err = fmt.Fprintln(out, terminalText(msg.Text)); err != nil {
						response.Body.Close()
						return err
					}
				}
			}
			if event.Type == "work.completed" || event.Type == "work.failed" || event.Type == "work.cancelled" {
				var detail struct {
					Error string `json:"error"`
				}
				if event.Type == "work.failed" {
					if err := json.Unmarshal(event.Data, &detail); err != nil {
						response.Body.Close()
						return err
					}
				}
				work.State, work.Error, work.Result = strings.TrimPrefix(event.Type, "work."), detail.Error, strings.Join(parts, "\n\n")
				ended = true
				break
			}
		}
		scanErr := scanner.Err()
		response.Body.Close()
		if ended {
			continue
		}
		if ctx.Err() != nil {
			return fmt.Errorf("stopped waiting for work %s: %w", work.ID, ctx.Err())
		}
		// A bounded HTTP connection may time out; resume the same event cursor.
		if scanErr != nil {
			var timeout interface{ Timeout() bool }
			if !errors.Is(scanErr, io.ErrUnexpectedEOF) && !(errors.As(scanErr, &timeout) && timeout.Timeout()) {
				return scanErr
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stopped waiting for work %s: %w", work.ID, ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func addChat(root *cobra.Command, o *options) {
	var session, target string
	var stream bool
	chat := command("chat [TEXT...]", "Send all words as one message to the primary session or --session ID", cobra.ArbitraryArgs, func(c *cobra.Command, args []string) error {
		selected := session
		text := strings.Join(args, " ")
		piped := false
		if f, ok := c.InOrStdin().(*os.File); ok {
			if st, e := f.Stat(); e == nil {
				piped = st.Mode()&os.ModeCharDevice == 0
			}
		} else {
			piped = true
		}
		if text == "-" || (text == "" && piped) {
			b, e := io.ReadAll(io.LimitReader(c.InOrStdin(), 200001))
			if e != nil {
				return e
			}
			text = string(b)
		}
		if strings.TrimSpace(text) == "" || len(text) > 200000 {
			return exit(2, errors.New("message must contain 1–200000 bytes"))
		}
		cfg, err := o.config()
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(c, o, 0)
		defer cancel()
		client, err := o.connected(ctx, cfg)
		if err != nil {
			return err
		}
		defer client.http.CloseIdleConnections()
		if selected == "" {
			var primary chatdata.Session
			err = client.request(ctx, http.MethodGet, "/api/v1/sessions/primary", nil, &primary)
			var apiErr *apiError
			if errors.As(err, &apiErr) && apiErr.status == 404 {
				err = client.request(ctx, http.MethodPut, "/api/v1/sessions/primary", nil, &primary)
			}
			if err != nil {
				return err
			}
			selected = primary.ID
		}
		return client.chat(ctx, selected, text, c.OutOrStdout(), stream, o.json, target)
	})
	chat.Flags().StringVar(&session, "session", "", "Session ID (default primary)")
	chat.Flags().StringVar(&target, "target-work", "", "Append input to an in-flight work")
	chat.Flags().BoolVar(&stream, "stream", false, "Print each complete assistant message as it arrives, or NDJSON events with --json")
	root.AddCommand(chat, command("history SESSION", "Read recent messages", cobra.ExactArgs(1), func(c *cobra.Command, args []string) error {
		cfg, err := o.config()
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(c, o, 12*time.Second)
		defer cancel()
		client, err := o.connected(ctx, cfg)
		if err != nil {
			return err
		}
		defer client.http.CloseIdleConnections()
		return client.history(ctx, args[0], c.OutOrStdout())
	}))
}
