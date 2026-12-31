package apischema

// CardFields describes the discriminated variants written by Card.MarshalJSON.
// All variants carry kind, id and title. A trailing ? marks an optional field.
var CardFields = map[string][]string{
	"app":               {"icon?"},
	"idea":              {"summary?", "iconName?", "selectedItemIds?"},
	"feed_post":         {"summary?", "iconName?"},
	"goal":              {"sessionId", "summary?"},
	"task":              {},
	"mail_thread":       {},
	"model_setup":       {},
	"connector_connect": {},
	"widget":            {"sessionId", "summary?"},
	"sticker":           {"summary", "mediaType", "width", "height"},
	"link":              {"url"},
	"browser_run":       {"summary?", "url?"},
	"avatar_share":      {"sessionId", "artifactId", "summary?"},
	"alarm":             {"schedule", "expectedFireAt?"},
	"skin":              {"skinId", "name", "previousSkinId?", "previousName?", "previousBubbleSource?"},
}
