package dom

// ActionEvidence is a bounded, host-collected description of the actual target.
// DOM strings remain untrusted page data. It excludes input values and cookies.
type ActionEvidence struct {
	Operation          string `json:"operation"`
	Tag                string `json:"tag,omitempty"`
	Role               string `json:"role,omitempty"`
	InputType          string `json:"input_type,omitempty"`
	Text               string `json:"text,omitempty"`
	AriaLabel          string `json:"aria_label,omitempty"`
	Placeholder        string `json:"placeholder,omitempty"`
	ID                 string `json:"id,omitempty"`
	Class              string `json:"class,omitempty"`
	Name               string `json:"name,omitempty"`
	ContentEditable    bool   `json:"content_editable"`
	FormMethod         string `json:"form_method,omitempty"`
	FormAction         string `json:"form_action,omitempty"`
	HasSensitiveFields bool   `json:"has_sensitive_fields"`
	Href               string `json:"href,omitempty"`
	Visible            bool   `json:"visible"`
	Disabled           bool   `json:"disabled"`
	Classification     string `json:"classification"`
	Reason             string `json:"reason"`
}

// PreparedTarget stays inside the host; neither model nor HTTP can supply it.
type PreparedTarget struct {
	Evidence  ActionEvidence
	Ref       string
	Signature string
	PageURL   string
	PageTitle string
}
