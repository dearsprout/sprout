package web

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

type Snapshots interface {
	SavePublicPage(context.Context, string, publicweb.Page) (string, error)
	ReadPublicPage(context.Context, string, string) (publicweb.Page, error)
}
type Reader func(context.Context, string) (publicweb.Page, error)

type View struct {
	publicweb.Page
	URLID      string `json:"url_id"`
	SnapshotID string `json:"snapshot_id,omitempty"`
	LineStart  int    `json:"line_start"`
	NextLine   *int   `json:"next_line,omitempty"`
	TotalLines int    `json:"total_lines"`
}

func SourceID(address string) string { return "u" + publicweb.Digest([]byte(address))[:24] }

// Observations must be built by the host from paired successful receipts and
// trusted input. A hash on its own never grants access to a destination.
type Observations struct {
	URLs   []string
	Opened []View
}

var ErrSource = errors.New("URL source missing: use a supplied address, a search result or an observed link")
var ErrSnapshot = errors.New("open the source page before selecting a link or reading a snapshot")
var ErrWindow = errors.New("invalid line_start")
var ErrMaxAge = errors.New("invalid max_age_minutes")

func (o Observations) Resolve(id string, outlink int) (string, error) {
	matches := func(u string) bool { return publicweb.AllowedURL(u) && (id == u || id == SourceID(u)) }
	if outlink < 0 {
		return "", ErrSource
	}
	for i := len(o.Opened) - 1; i >= 0; i-- {
		page := o.Opened[i]
		if page.Status != "success" {
			continue
		}
		if matches(page.URL) || matches(page.FinalURL) {
			if outlink == 0 {
				if matches(page.FinalURL) {
					return page.FinalURL, nil
				}
				return page.URL, nil
			}
			for _, link := range page.Links {
				if link.Index == outlink && publicweb.AllowedURL(link.URL) {
					return link.URL, nil
				}
			}
			return "", ErrSource
		}
		if outlink == 0 {
			for _, link := range page.Links {
				if matches(link.URL) {
					return link.URL, nil
				}
			}
		}
	}
	if outlink != 0 {
		return "", ErrSnapshot
	}
	for _, u := range o.URLs {
		if matches(u) {
			return u, nil
		}
	}
	return "", ErrSource
}
func (o Observations) Citation(id string) (string, error) {
	address, err := o.Resolve(id, 0)
	if err != nil {
		return "", err
	}
	for i := len(o.Opened) - 1; i >= 0; i-- {
		p := o.Opened[i]
		if p.Status == "success" && (p.URL == address || p.FinalURL == address) && publicweb.AllowedURL(p.FinalURL) {
			address = p.FinalURL
			break
		}
	}
	u := Canonical(address)
	if u == "" {
		return "", ErrSource
	}
	return u, nil
}

type Pages struct {
	Observations
	Reader Reader
	Store  Snapshots
	Scope  string
}

func (p Pages) snapshot(ctx context.Context, address string) (publicweb.Page, string, error) {
	for i := len(p.Opened) - 1; i >= 0; i-- {
		v := p.Opened[i]
		if v.Status != "success" || v.URL != address && v.FinalURL != address {
			continue
		}
		if p.Store == nil || v.SnapshotID == "" {
			break
		}
		doc, err := p.Store.ReadPublicPage(ctx, p.Scope, v.SnapshotID)
		if err != nil || doc.Status != "success" || doc.URL != address && doc.FinalURL != address {
			return publicweb.Page{}, "", ErrSnapshot
		}
		return doc, v.SnapshotID, nil
	}
	return publicweb.Page{}, "", nil
}

func (p Pages) Open(ctx context.Context, id string, outlink, start int, age *int) (View, error) {
	if start < 0 {
		return View{}, ErrWindow
	}
	if age != nil && (*age < 0 || *age > 5256000) {
		return View{}, ErrMaxAge
	}
	address, err := p.Resolve(id, outlink)
	if err != nil {
		return View{}, err
	}
	var doc publicweb.Page
	var snapshot string
	if start > 0 || age != nil && *age > 0 {
		doc, snapshot, err = p.snapshot(ctx, address)
		if err != nil {
			return View{}, err
		}
		if age != nil && (*age == 0 || time.Since(doc.RetrievedAt) > time.Duration(*age)*time.Minute) {
			snapshot = ""
		}
	}
	if snapshot == "" {
		if start > 0 {
			return View{}, ErrSnapshot
		}
		doc, err = p.Reader(ctx, address)
		if err != nil || ctx.Err() != nil {
			return View{}, errors.Join(err, ctx.Err())
		}
		if doc.URL != address {
			return View{}, ErrSource
		}
		if p.Store != nil && doc.Status == "success" {
			snapshot, err = p.Store.SavePublicPage(ctx, p.Scope, doc)
			if err != nil {
				return View{}, err
			}
		}
	}
	return Window(doc, snapshot, start)
}

func lines(page publicweb.Page) []publicweb.Paragraph {
	var result []publicweb.Paragraph
	for _, p := range page.Paragraphs {
		for _, text := range strings.Split(p.Text, "\n") {
			r := []rune(text)
			for len(r) > 200 {
				result = append(result, publicweb.Paragraph{Index: len(result), Text: string(r[:200])})
				r = r[200:]
			}
			result = append(result, publicweb.Paragraph{Index: len(result), Text: string(r)})
		}
	}
	return result
}

const WindowLines = 40

func Window(doc publicweb.Page, snapshot string, start int) (View, error) {
	all := lines(doc)
	if start < 0 || start > len(all) {
		return View{}, ErrWindow
	}
	end := min(start+WindowLines, len(all))
	doc.Paragraphs = all[start:end]
	v := View{Page: doc, URLID: SourceID(doc.URL), SnapshotID: snapshot, LineStart: start, TotalLines: len(all)}
	if end < len(all) {
		v.NextLine = &end
	}
	return v, nil
}
func (p Pages) Find(ctx context.Context, id, pattern string) ([]publicweb.Paragraph, error) {
	address, err := p.Resolve(id, 0)
	if err != nil {
		return nil, err
	}
	doc, snapshot, err := p.snapshot(ctx, address)
	if err != nil || snapshot == "" {
		return nil, ErrSnapshot
	}
	return Find(doc, pattern)
}
func Find(doc publicweb.Page, pattern string) ([]publicweb.Paragraph, error) {
	if doc.Status != "success" {
		return nil, ErrSnapshot
	}
	if strings.TrimSpace(pattern) == "" || len(pattern) > 512 {
		return nil, errors.New("invalid search pattern")
	}
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, err
	}
	matches := []publicweb.Paragraph{}
	for _, line := range lines(doc) {
		if re.MatchString(line.Text) {
			matches = append(matches, line)
		}
		if len(matches) == 40 {
			break
		}
	}
	return matches, nil
}
