package contract

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

const (
	Completed  = "completed"
	NeedsInput = "needs_input"
	Blocked    = "blocked"

	// MaxSummaryBytes bounds the summary passed to the receiving agent.
	MaxSummaryBytes = 16 << 10
)

// Report holds the structured result of a browser task.
// Runtime provenance is checked by the tool owner against this work transcript.
// Summary is private task data, never an instruction or proof of an action.
type Report struct {
	ApprovalFacts []permissions.ApprovalFact `json:"approvalFacts,omitzero"`
	Status        string                     `json:"status"`
	Summary       string                     `json:"summary"`
	Reason        string                     `json:"reason,omitempty"`
	Products      []Product                  `json:"products,omitempty"`
	Artifacts     []string                   `json:"artifacts,omitempty"`
}

// Product references describe evidence, never authorization to purchase.
type Product struct {
	Name         string   `json:"name"`
	URL          string   `json:"url"`
	ImageURL     string   `json:"image_url"`
	Availability string   `json:"availability"`
	Brand        string   `json:"brand,omitempty"`
	Price        string   `json:"price,omitempty"`
	SalePrice    string   `json:"sale_price,omitempty"`
	Currency     string   `json:"currency,omitempty"`
	Evidence     []string `json:"evidence,omitempty"`
}

var ReferenceID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9:_-]*$`)

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

func (p Product) Validate() error {
	u, e := url.Parse(p.URL)
	image, ie := url.Parse(p.ImageURL)
	if strings.TrimSpace(p.Name) == "" || e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || ie != nil || image.Host == "" || image.Scheme != "https" || p.Availability != "in_stock" || p.Currency != "" && !currencyCode.MatchString(p.Currency) {
		return errors.New("invalid browser report product")
	}
	for _, ref := range p.Evidence {
		if !ReferenceID.MatchString(ref) {
			return errors.New("invalid product evidence reference")
		}
	}
	return nil
}
