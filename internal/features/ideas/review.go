package ideas

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// ReviewContract binds each visible promise to its immutable source material.
type ReviewContract struct {
	SceneDate string           `json:"sceneDate,omitempty"`
	Key       string           `json:"key"`
	Digest    string           `json:"digest"`
	Kind      string           `json:"kind"`
	Detail    ideasdata.Detail `json:"detail"`
	Boundary  string           `json:"boundary"`
	Items     []ReviewTarget   `json:"items"`
}

type ReviewTarget struct {
	ItemID  string `json:"itemId"`
	Digest  string `json:"digest"`
	Content string `json:"content"`
}

func reviewDigest(value any) string {
	raw, err := reviewJSON(value)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// JSONB rewrites object order, whitespace and number spelling. Bind semantic
// JSON without converting exact integers through float64; authored strings
// remain byte-for-byte unchanged.
func reviewJSON(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err = decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	var normalize func(any) (any, error)
	normalize = func(v any) (any, error) {
		switch x := v.(type) {
		case json.Number:
			s := string(x)
			sign := ""
			if strings.HasPrefix(s, "-") {
				sign, s = "-", s[1:]
			}
			exponent := 0
			if at := strings.IndexAny(s, "eE"); at >= 0 {
				n, err := strconv.Atoi(s[at+1:])
				if err != nil || n > 1000000 || n < -1000000 {
					return nil, recorderr.ErrInvalid
				}
				exponent, s = n, s[:at]
			}
			if at := strings.IndexByte(s, '.'); at >= 0 {
				exponent -= len(s) - at - 1
				s = s[:at] + s[at+1:]
			}
			s = strings.TrimLeft(s, "0")
			if s == "" {
				return json.Number("0"), nil
			}
			trimmed := strings.TrimRight(s, "0")
			exponent += len(s) - len(trimmed)
			s = trimmed
			if exponent != 0 {
				s += "e" + strconv.Itoa(exponent)
			}
			return json.Number(sign + s), nil
		case map[string]any:
			for key, item := range x {
				value, err := normalize(item)
				if err != nil {
					return nil, err
				}
				x[key] = value
			}
		case []any:
			for i, item := range x {
				value, err := normalize(item)
				if err != nil {
					return nil, err
				}
				x[i] = value
			}
		}
		return v, nil
	}
	decoded, err = normalize(decoded)
	if err != nil {
		return nil, err
	}
	return json.Marshal(decoded)
}

func ProposalDigest(p ideasdata.Proposal) string {
	detail := p.Detail
	detail.ID = ""   // Assigned storage identity is not authored content.
	detail.Icon = "" // Display metadata is assigned at publication, after review.
	if len(p.Sections) == 0 {
		p.Sections = nil
	}
	// Only authored fields participate in the binding. Cards without a
	// category still have the exact digest of their original reviewed content.
	type authoredDetail struct {
		ideasdata.Detail
		Category string `json:"category,omitempty"`
	}
	return reviewDigest(struct {
		Key      string
		Detail   authoredDetail
		Sections map[string]string
		Build    *ideasdata.BuildSpec
	}{p.Key, authoredDetail{detail, detail.Category}, p.Sections, p.Build})
}

func CompileReview(ctx context.Context, p ideasdata.Proposal) (ReviewContract, error) {
	if !proposalKey.MatchString(p.Key) {
		return ReviewContract{}, recorderr.ErrInvalid
	}
	if err := validateProposalContent(p.Detail, p.Sections, p.Build); err != nil {
		return ReviewContract{}, err
	}
	c := ReviewContract{Key: p.Key, SceneDate: p.SceneDate, Digest: ProposalDigest(p), Kind: "markdown", Detail: p.Detail}
	if c.Digest == "" {
		return ReviewContract{}, recorderr.ErrInvalid
	}
	if p.Build != nil {
		c.Kind = p.Build.Kind
	}
	for _, capability := range Capabilities() {
		if capability.Kind == c.Kind {
			c.Boundary = capability.Boundary
		}
	}
	for _, item := range p.Detail.Items {
		content := p.Sections[item.ID]
		if p.Build != nil {
			content = p.Build.Materials[item.ID]
		}
		c.Items = append(c.Items, ReviewTarget{ItemID: item.ID, Digest: reviewDigest(content), Content: content})
	}
	return c, nil
}

func (c ReviewContract) Validate(a ideasdata.Assessment) error {
	if a.Key != c.Key || a.Digest != c.Digest || !validText(a.Reason, 2400, true) || len(a.Bindings) != len(c.Items) {
		return fmt.Errorf("%w: idea review does not bind this build", recorderr.ErrInvalid)
	}
	for _, score := range []int{a.Feasibility, a.Personalization, a.Novelty, a.Value, a.Craft} {
		if score < 1 || score > 5 {
			return fmt.Errorf("%w: invalid idea review score", recorderr.ErrInvalid)
		}
	}
	seen := map[string]bool{}
	for _, binding := range a.Bindings {
		var target *ReviewTarget
		for i := range c.Items {
			if c.Items[i].ItemID == binding.ItemID {
				target = &c.Items[i]
			}
		}
		if target == nil || seen[binding.ItemID] || binding.TargetDigest != target.Digest ||
			!validText(binding.Quote, 1600, true) || !strings.Contains(target.Content, binding.Quote) {
			return fmt.Errorf("%w: review must cite actual selected output", recorderr.ErrInvalid)
		}
		seen[binding.ItemID] = true
	}
	return nil
}

// A saved verdict is useful only for the exact immutable promise and output.
// This does not turn a model's semantic judgment into a mathematical proof.
func CheckReview(ctx context.Context, p ideasdata.Proposal) error {
	if p.Review == nil {
		return fmt.Errorf("%w: missing independent idea review", recorderr.ErrInvalid)
	}
	c, err := CompileReview(ctx, p)
	if err != nil {
		return err
	}
	if err = c.Validate(*p.Review); err != nil {
		return err
	}
	if !p.Review.Deliverable() {
		return fmt.Errorf("%w: idea promises are not supported", recorderr.ErrInvalid)
	}
	return nil
}
