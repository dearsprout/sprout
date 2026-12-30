package contract

import "context"

type Observation struct {
	View   string   `json:"view,omitempty"`
	Query  string   `json:"query,omitempty"`
	Ref    string   `json:"ref,omitempty"`
	Fields []string `json:"fields,omitempty"`
}

func (o Observation) Valid() bool {
	if o.View != "" && o.View != "auto" && o.View != "text" && o.View != "element" {
		return false
	}
	if o.View == "element" && o.Ref == "" {
		return false
	}
	seen := map[string]bool{}
	for _, f := range o.Fields {
		if seen[f] {
			return false
		}
		seen[f] = true
		switch f {
		case "text", "value", "href", "image_url", "role", "name", "state":
		default:
			return false
		}
	}
	return o.Ref == "" || o.View == "element"
}

type ObservationEngine interface {
	Observe(context.Context, Observation) (Page, error)
}
