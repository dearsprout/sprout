package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

type mailQuery struct {
	Folder, Query, From, To, Subject, StartDate, EndDate string
	Unread, Starred                                      *bool
	Limit, Offset                                        int
}

func (a mailQuery) criteria() imap.SearchCriteria {
	var q imap.SearchCriteria
	q.Since, _ = time.Parse(time.DateOnly, a.StartDate)
	if end, e := time.Parse(time.DateOnly, a.EndDate); e == nil {
		q.Before = end.AddDate(0, 0, 1)
	}
	if a.Unread != nil {
		if *a.Unread {
			q.NotFlag = append(q.NotFlag, imap.FlagSeen)
		} else {
			q.Flag = append(q.Flag, imap.FlagSeen)
		}
	}
	if a.Starred != nil {
		if *a.Starred {
			q.Flag = append(q.Flag, imap.FlagFlagged)
		} else {
			q.NotFlag = append(q.NotFlag, imap.FlagFlagged)
		}
	}
	for _, h := range []imap.SearchCriteriaHeaderField{{Key: "From", Value: a.From}, {Key: "To", Value: a.To}, {Key: "Subject", Value: a.Subject}} {
		if h.Value != "" {
			q.Header = append(q.Header, h)
		}
	}
	if a.Query != "" {
		q.Text = []string{a.Query}
	}
	return q
}

func searchUIDs(c *imapclient.Client, q imap.SearchCriteria) ([]imap.UID, error) {
	res, err := c.UIDSearch(&q, nil).Wait()
	if err != nil {
		return nil, err
	}
	// Never expand arbitrary ranges from ESEARCH.
	set, ok := res.All.(imap.UIDSet)
	if !ok || set.Dynamic() {
		return nil, cc.ErrResponseWithheld
	}
	var total int64
	for _, r := range set {
		total += int64(r.Stop) - int64(r.Start) + 1
		if r.Start == 0 || r.Stop < r.Start || total > 1_000_000 {
			return nil, cc.ErrResponseWithheld
		}
	}
	ids := res.AllUIDs()
	slices.Sort(ids)
	slices.Reverse(ids)
	return ids, nil
}

func mailEnvelopes(c *imapclient.Client, ids []imap.UID) (map[imap.UID]*imapclient.FetchMessageBuffer, error) {
	rows, err := c.Fetch(imap.UIDSetNum(ids...), &imap.FetchOptions{UID: true, Envelope: true, Flags: true}).Collect()
	if err != nil {
		return nil, cc.ErrProviderUnreachable
	}
	byID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(rows))
	for _, m := range rows {
		if m.Envelope != nil && m.UID != 0 {
			m.Envelope.Subject = displayHeader(m.Envelope.Subject)
			byID[m.UID] = m
		}
	}
	return byID, nil
}

func mailListRow(m *imapclient.FetchMessageBuffer, folder string, validity uint32, v auth.Credential) (map[string]any, error) {
	h := m.Envelope
	row := map[string]any{"messageId": MessageID(v, folder, validity, m.UID), "subject": h.Subject, "date": h.Date, "unread": !hasFlag(m.Flags, imap.FlagSeen), "starred": hasFlag(m.Flags, imap.FlagFlagged), "draft": hasFlag(m.Flags, imap.FlagDraft)}
	if len(h.From) > 0 {
		row["from"] = displayHeader(h.From[0].Addr())
	}
	if _, e := safeMail(row, v.Secret); e != nil {
		return map[string]any{"withheld": true}, e
	}
	// Truncation can turn the prefix of a long identifier into a code.
	if short := guard.ShortText(250, h.Subject); short != h.Subject {
		if _, e := safeMail(short, v.Secret); e != nil {
			return map[string]any{"withheld": true}, e
		}
		row["subject"] = short
	}
	return row, nil
}

func (a mailQuery) page(rows []any, total int) map[string]any {
	out := map[string]any{"folder": a.Folder, "total": total, "items": rows}
	if a.Offset+a.Limit < total {
		out["nextOffset"] = a.Offset + a.Limit
	}
	return out
}

func envelopeAddresses(list []imap.Address) string {
	var out strings.Builder
	for _, addr := range list {
		out.WriteString(displayHeader(addr.Name))
		out.WriteByte(' ')
		out.WriteString(displayHeader(addr.Addr()))
		out.WriteByte('\n')
	}
	return out.String()
}

func mailContains(text, query string) bool {
	return query == "" || strings.Contains(strings.ToLower(text), strings.ToLower(query))
}

func (a mailQuery) match(c *imapclient.Client, m *imapclient.FetchMessageBuffer, secret string, request *mailFetch) (bool, error) {
	h := m.Envelope
	from, to, copyTo := envelopeAddresses(h.From), envelopeAddresses(h.To), envelopeAddresses(h.Cc)
	if _, e := safeMail([]string{from, to, copyTo, h.Subject}, secret); e != nil {
		return false, e
	}
	if !mailContains(from, a.From) || !mailContains(to, a.To) || !mailContains(h.Subject, a.Subject) {
		return false, nil
	}
	if a.Query == "" || mailContains(from+to+copyTo+h.Subject, a.Query) {
		return true, nil
	}
	request.subject = h.Subject
	msg, err := request.fetch(c, m.UID, secret)
	if err != nil {
		return false, err
	}
	return mailContains(msg.Body, a.Query), nil
}

func localMailSearch(ctx context.Context, c *imapclient.Client, v auth.Credential, a mailQuery, q imap.SearchCriteria, validity uint32) (json.RawMessage, error) {
	// Reserve time to return completed rows, even if the next FETCH stalls.
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		reserve := min(3*time.Second, max(0, time.Until(deadline)/2))
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-reserve))
		defer cancel()
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	q.Header, q.Text = nil, nil
	ids, err := searchUIDs(c, q)
	if err != nil {
		return nil, cc.ErrProviderUnreachable
	}
	limit := 2000
	if a.Query != "" {
		limit = 100
	}
	request := mailFetch{command: "search", budget: MaxSize}
	rows := []any{}
	total, checked, skipped := 0, 0, 0
	reason := ""
	// Keep only this page. No second FETCH is needed on a closed connection.
scan:
	for batch := range slices.Chunk(ids[:min(limit, len(ids))], 100) {
		envelopes, err := mailEnvelopes(c, batch)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			return nil, err
		}
		for _, id := range batch {
			if ctx.Err() != nil {
				break scan
			}
			msg := envelopes[id]
			if msg == nil {
				checked++
				skipped++
				continue
			}
			match, e := a.match(c, msg, v.Secret, &request)
			if ctx.Err() != nil {
				break scan
			}
			if errors.Is(e, oversizedMail) {
				reason = "已达到正文读取上限。"
				break scan
			}
			if errors.Is(e, cc.ErrProviderUnreachable) {
				return nil, e
			}
			checked++
			if e != nil {
				skipped++
				continue
			}
			if !match {
				continue
			}
			row, e := mailListRow(msg, a.Folder, validity, v)
			if e != nil {
				skipped++
				continue
			}
			if total >= a.Offset && len(rows) < a.Limit {
				rows = append(rows, row)
			}
			total++
		}
	}
	out := a.page(rows, total)
	out["searched"] = checked
	warning := ""
	if checked < len(ids) {
		if ctx.Err() != nil {
			reason = "搜索时间不足。"
		}
		out["partial"] = true
		warning = fmt.Sprintf("%s只查了最近 %d 封，更早的邮件未查，请缩小日期范围。", reason, checked)
	}
	if skipped > 0 {
		out["skipped"] = skipped
		warning += fmt.Sprintf("已跳过 %d 封被扣留或无法读取的邮件。", skipped)
	}
	if warning != "" {
		out["warning"] = warning
	}
	return safeMail(out, v.Secret)
}

func (p *Client) mailList(ctx context.Context, m Mailbox, c *imapclient.Client, v auth.Credential, a mailQuery) (json.RawMessage, error) {
	if c.Caps().Has(imap.CapEnable) && c.Caps().Has(imap.CapUTF8Accept) {
		_, _ = c.Enable(imap.CapUTF8Accept).Wait()
	}
	validity, err := selectMail(c, a.Folder, false)
	if err != nil {
		return nil, err
	}
	q := a.criteria()
	ids, err := searchUIDs(c, q)
	if err != nil && !errors.Is(err, cc.ErrResponseWithheld) {
		var status *imap.Error
		unicodeQuery := strings.IndexFunc(a.Query+a.From+a.To+a.Subject, func(r rune) bool { return r > 127 }) >= 0
		if !unicodeQuery || !errors.As(err, &status) {
			return nil, cc.ErrProviderUnreachable
		}
		// A rejection before literal continuation invalidates the IMAP
		// encoder. Re-open only for this read, never replay a write.
		_ = c.Close()
		c, err = p.OpenInbox(ctx, m, v)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		validity, err = selectMail(c, a.Folder, false)
		if err != nil {
			return nil, err
		}
		return localMailSearch(ctx, c, v, a, q, validity)
	}
	if err != nil {
		return nil, err
	}
	rows := []any{}
	if a.Offset < len(ids) {
		page := ids[a.Offset:min(len(ids), a.Offset+a.Limit)]
		envelopes, e := mailEnvelopes(c, page)
		if e != nil {
			return nil, e
		}
		for _, id := range page {
			if msg := envelopes[id]; msg != nil {
				row, _ := mailListRow(msg, a.Folder, validity, v)
				rows = append(rows, row)
			}
		}
	}
	return safeMail(a.page(rows, len(ids)), v.Secret)
}

func hasFlag(flags []imap.Flag, flag imap.Flag) bool {
	return slices.ContainsFunc(flags, func(f imap.Flag) bool { return strings.EqualFold(string(f), string(flag)) })
}
