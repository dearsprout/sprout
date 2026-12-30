// Package web owns public search policy and text document navigation.
package web

import (
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

type SourceDef struct {
	ID        string        `yaml:"id"`
	Amends    string        `yaml:"amends,omitempty"`
	Engine    string        `yaml:"engine"`
	Enabled   *bool         `yaml:"enabled,omitempty"`
	Verticals []string      `yaml:"verticals"`
	Weight    float64       `yaml:"weight"`
	Timeout   time.Duration `yaml:"timeout"`
	Rate      string        `yaml:"rate"`
	Secret    string        `yaml:"secret"`
	Quota     struct {
		Monthly int `yaml:"monthly"`
	} `yaml:"quota"`
	Params Params `yaml:"params"`
}

// A closed parameter set prevents a definition from supplying credentials,
// arbitrary headers or an alternate destination for authenticated requests.
type Params struct {
	URL            string   `yaml:"url"`
	Engines        string   `yaml:"engines"`
	Topic          string   `yaml:"topic"`
	NewsTimeRange  string   `yaml:"news_time_range"`
	NewsMinResults *int     `yaml:"news_min_results"`
	Timespan       string   `yaml:"timespan"`
	SourceLang     []string `yaml:"sourcelang"`
	Language       string   `yaml:"language"`
}

func (d SourceDef) Clone() SourceDef {
	if n := d.Params.NewsMinResults; n != nil {
		value := *n
		d.Params.NewsMinResults = &value
	}
	d.Verticals = slices.Clone(d.Verticals)
	d.Params.SourceLang = slices.Clone(d.Params.SourceLang)
	if d.Enabled != nil {
		b := *d.Enabled
		d.Enabled = &b
	}
	return d
}
func (d SourceDef) Active() bool { return d.Enabled == nil || *d.Enabled }

var name = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$")
var invalidSource = errors.New("invalid public search source")

func ParseSource(id string, raw []byte, base SourceDef, decode func([]byte, any) error) (SourceDef, error) {
	var d SourceDef
	if decode(raw, &d) != nil || d.ID != id {
		return SourceDef{}, invalidSource
	}
	if d.Amends != "" {
		if d.Amends != id || base.ID != id {
			return SourceDef{}, invalidSource
		}
		d = base.Clone()
	} else {
		d = SourceDef{Weight: 1, Timeout: 8 * time.Second}
	}
	if decode(raw, &d) != nil {
		return SourceDef{}, invalidSource
	}
	d.Amends = ""
	if d.Engine == "gdelt" && d.Rate == "" {
		d.Rate = "1/5s"
	}
	if d.Engine == "tavily" && d.Quota.Monthly == 0 {
		d.Quota.Monthly = 1000
	}
	return d, d.Validate()
}

func (d SourceDef) rate() (int, time.Duration, error) {
	if d.Rate == "" {
		return 0, 0, nil
	}
	n, span, _ := strings.Cut(d.Rate, "/")
	count, e := strconv.Atoi(n)
	dur, err := time.ParseDuration(span)
	if e != nil || err != nil || count < 1 || count > 10000 || dur <= 0 {
		return 0, 0, invalidSource
	}
	return count, dur, nil
}

func (d SourceDef) Validate() error {
	if !name.MatchString(d.ID) || len(d.Verticals) == 0 || !(d.Weight > 0 && d.Weight <= 100) || d.Timeout <= 0 || d.Timeout > time.Minute || d.Quota.Monthly < 0 {
		return invalidSource
	}
	for _, v := range d.Verticals {
		if !name.MatchString(v) {
			return invalidSource
		}
	}
	count, span, err := d.rate()
	if err != nil {
		return err
	}
	if d.Secret != "" && (!name.MatchString(d.Secret) || !slices.Contains([]string{"github", "baidu", "perplexity", "tavily", "searxng"}, d.Engine)) {
		return invalidSource
	}
	p := d.Params
	if (p.NewsTimeRange != "" || p.NewsMinResults != nil) && d.Engine != "tavily" ||
		!slices.Contains([]string{"", "day", "week", "month", "year"}, p.NewsTimeRange) ||
		p.NewsMinResults != nil && (*p.NewsMinResults < 0 || *p.NewsMinResults > 10) {
		return invalidSource
	}
	switch d.Engine {
	case "gdelt":
		if count != 1 || span < 5*time.Second {
			return invalidSource
		}
		if p.Timespan != "" && !regexp.MustCompile("^[1-9][0-9]{0,3}(min|h|d|w|m)$").MatchString(p.Timespan) {
			return invalidSource
		}
		for _, v := range p.SourceLang {
			if !regexp.MustCompile("^[a-z]{3}$").MatchString(v) {
				return invalidSource
			}
		}
	case "rss", "searxng":
		if !publicweb.AllowedURL(p.URL) {
			return invalidSource
		}
		u, _ := url.Parse(p.URL)
		if u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "news.google.com") || d.Engine == "searxng" && u.Scheme != "https" {
			return invalidSource
		}
	case "wikipedia":
		if p.Language != "" && !regexp.MustCompile("^[a-z]{2,12}(-[a-z]+)?$").MatchString(p.Language) {
			return invalidSource
		}
	case "tavily", "baidu", "perplexity":
		if d.Secret == "" {
			return invalidSource
		}
	case "runtime":
		if d.ID != "runtime" || d.Timeout > 45*time.Second {
			return invalidSource
		}
	case "hn", "github", "arxiv":
	default:
		return invalidSource
	}
	if p.URL != "" && d.Engine != "rss" && d.Engine != "searxng" || p.Engines != "" && d.Engine != "searxng" || p.Topic != "" && (d.Engine != "tavily" || p.Topic != "news" && p.Topic != "general") || (p.Timespan != "" || len(p.SourceLang) > 0) && d.Engine != "gdelt" || p.Language != "" && d.Engine != "wikipedia" {
		return invalidSource
	}
	return nil
}

type Source struct {
	Def    SourceDef
	Engine Engine
}
