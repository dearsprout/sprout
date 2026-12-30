package publicweb

import (
	"strings"

	web "github.com/dearsprout/sprout/internal/shared/publicweb"
)

// Annotate the capture without removing lines needed by browser.open, page
// screening or citation replay. Boilerplate stays excluded even if it wraps
// article cards, and an article's own heading is part of the article.
func contentRegion(parent web.Region, tag string, attrs map[string]string) web.Region {
	if parent == web.Boilerplate {
		return parent
	}
	switch tag {
	case "nav", "footer", "aside":
		return web.Boilerplate
	case "header":
		if parent == "" {
			return web.Boilerplate
		}
	}
	switch strings.ToLower(attrs["role"]) {
	case "navigation", "contentinfo", "complementary", "banner", "menu", "search":
		return web.Boilerplate
	case "main":
		tag = "main"
	case "article":
		tag = "article"
	}
	for _, name := range strings.Fields(strings.ToLower(attrs["class"] + " " + attrs["id"])) {
		switch name {
		case "nav", "navigation", "navbar", "footer", "site-footer", "sidebar", "breadcrumb", "breadcrumbs", "related", "related-posts", "related-articles", "recommended", "recommendations", "recommended-articles", "more-stories", "share-buttons", "cookie-banner":
			return web.Boilerplate
		case "article-body", "post-content", "entry-content", "markdown-body", "article-content", "story-body":
			tag = "article"
		}
	}
	if tag == "article" || strings.EqualFold(attrs["itemprop"], "articleBody") {
		return web.Article
	}
	if tag == "main" && parent == "" {
		return web.Main
	}
	return parent
}
