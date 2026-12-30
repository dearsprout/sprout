package registry

import (
	"github.com/dearsprout/sprout/extensions"
	"testing"
	"testing/fstest"
)

func TestSearchSourceLevelsAndIsolation(t *testing.T) {
	files := func(s string) fstest.MapFS {
		return fstest.MapFS{"search-sources/gdelt-news.yaml": {Data: []byte("id: gdelt-news\n" + s)}}
	}
	instance := files("amends: gdelt-news\nweight: 2")
	work := files("amends: gdelt-news\nenabled: false")
	load := func() (*Catalog, error) {
		return Load([]Level{{"builtin", extensions.SearchSources}, {"instance", instance}, {"workspace", work}})
	}
	c, e := load()
	if e != nil {
		t.Fatal(e)
	}
	if len(c.SearchSources()) < 6 {
		t.Fatal("missing defaults")
	}
	for i, d := range c.SearchSources() {
		if d.ID != "gdelt-news" {
			continue
		}
		if d.Weight != 2 || d.Active() || d.Rate != "1/6s" {
			t.Fatal(d)
		}
		d.Params.SourceLang[0] = "bad"
		*d.Enabled = true
		if fresh := c.SearchSources()[i]; fresh.Active() || fresh.Params.SourceLang[0] != "eng" {
			t.Fatal("mutable")
		}
	}
	for _, s := range []string{"amends: gdelt-news\nrate: 2/1s", "engine: rss\nverticals: [news]\nparams: {url: 'https://news.google.com/rss'}", "engine: tavily\nverticals: [news]\nsecret: key", "amends: gdelt-news\nparams: {api_key: test}", "amends: gdelt-news\nweight: .nan"} {
		work = files(s)
		if _, e := load(); e == nil {
			t.Fatal(s)
		}
	}
}
