package rss

import (
	"context"
	"encoding/xml"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"html"
	"net/url"
	"regexp"
	"strings"
)

type item struct {
	Title       string `xml:"title"`
	Description string `xml:"description"`
	Summary     string `xml:"summary"`
	PubDate     string `xml:"pubDate"`
	Published   string `xml:"published"`
	Links       []struct {
		Text string `xml:",chardata"`
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
	} `xml:"link"`
}

var tags = regexp.MustCompile("<[^>]*>")

func New(d web.SourceDef, _ string, transport web.Transport) web.Engine {
	return web.EngineFunc(func(ctx context.Context, q web.Query) ([]web.Result, error) {
		raw, err := q.Send(ctx, transport, web.Request{URL: d.Params.URL})
		if err != nil {
			return nil, err
		}
		var data struct {
			XMLName xml.Name
			Channel *struct {
				Items []item `xml:"item"`
			} `xml:"channel"`
			Entries []item `xml:"entry"`
		}
		if err = xml.Unmarshal(raw, &data); err != nil {
			return nil, err
		}
		items := data.Entries
		if data.XMLName.Local == "rss" && data.Channel != nil {
			items = data.Channel.Items
		} else if data.XMLName.Local != "feed" {
			return nil, errors.New("expected RSS or Atom")
		}
		base, err := url.Parse(d.Params.URL)
		if err != nil {
			return nil, err
		}
		var hits []web.Result
		for _, e := range items {
			var address string
			for _, link := range e.Links {
				if link.Rel != "" && link.Rel != "alternate" {
					continue
				}
				address = strings.TrimSpace(link.Text)
				if link.Href != "" {
					address = link.Href
				}
				if address != "" {
					break
				}
			}
			if u, err := base.Parse(address); err == nil && address != "" {
				address = u.String()
			}
			summary := e.Description
			if summary == "" {
				summary = e.Summary
			}
			pub := e.PubDate
			if pub == "" {
				pub = e.Published
			}
			hits = append(hits, web.Result{Title: e.Title, URL: address, Snippet: html.UnescapeString(tags.ReplaceAllString(summary, "")), PublishedAt: pub})
		}
		return hits, nil
	})
}
