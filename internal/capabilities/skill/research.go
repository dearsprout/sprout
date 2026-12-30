package skill

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ResearchUse pins the exact instance policy and main instructions read by a
// background researcher. It grants no permission to run the described actions.
type ResearchUse struct {
	ID         string                `json:"id"`
	Version    string                `json:"version"`
	Revision   int64                 `json:"revision"`
	Scope      string                `json:"scope"`
	BodyDigest string                `json:"bodyDigest"`
	Resources  []ResearchResourceUse `json:"resources,omitempty"`
}

type ResearchEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Revision    int64  `json:"revision"`
	Scope       string `json:"scope"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
}

type ResearchSearch struct {
	Query     string          `json:"query"`
	Status    string          `json:"status"`
	Entries   []ResearchEntry `json:"entries"`
	Truncated bool            `json:"truncated,omitempty"`
}

type ResearchDocument struct {
	ResearchEntry
	Body          string                     `json:"body"`
	Use           ResearchUse                `json:"use"`
	ResourcePaths []string                   `json:"resourcePaths,omitempty"`
	Resources     []ResearchResourceDocument `json:"resources,omitempty"`
}

const ResearchBodyLimit = 16 << 10

func researchEntry(v View) ResearchEntry {
	status := "available"
	if !v.Available {
		status = "unavailable"
	}
	return ResearchEntry{ID: v.ID, Name: v.Name, Description: v.Description, Version: v.Version, Revision: v.Revision, Scope: v.Scope, Status: status, Reason: v.Reason}
}

// ResearchInventory follows initial prompt visibility. Explicit targeted
// ResearchSearch, like Search, can discover an excluded-from-prompt skill.
func (c *Catalog) ResearchInventory(ctx context.Context) ([]ResearchEntry, error) {
	if c == nil {
		return []ResearchEntry{}, nil
	}
	policies, err := c.policies(ctx)
	if err != nil {
		return nil, err
	}
	result := []ResearchEntry{}
	for _, item := range c.snapshotItems() {
		if !item.excludeFromPrompt {
			result = append(result, researchEntry(c.view(item, policies)))
		}
	}
	return result, nil
}

func validResearchQuery(query string) bool {
	return query == strings.TrimSpace(query) && utf8.ValidString(query) && utf8.RuneCountInString(query) >= 2 && len(query) <= 160 && !strings.ContainsFunc(query, unicode.IsControl)
}

// ResearchSearch never turns a permission denial into evidence of absence.
// It reads no body, attachments, account state, or external service.
func (c *Catalog) ResearchSearch(ctx context.Context, query string) (ResearchSearch, error) {
	result := ResearchSearch{Query: query, Status: "empty", Entries: []ResearchEntry{}}
	if !validResearchQuery(query) {
		return result, recorderr.ErrInvalid
	}
	if c == nil {
		return result, nil
	}
	policies, err := c.policies(ctx)
	if err != nil {
		return result, err
	}
	for _, item := range c.snapshotItems() {
		if !strings.Contains(strings.ToLower(item.ID+" "+item.Name+" "+item.Description+" "+item.Amends), strings.ToLower(query)) {
			continue
		}
		if len(result.Entries) == 6 {
			result.Truncated = true
			break
		}
		result.Entries = append(result.Entries, researchEntry(c.view(item, policies)))
	}
	if len(result.Entries) > 0 {
		result.Status = "found"
	}
	return result, nil
}

// researchMainCurrent compares only SKILL.md and its descriptor against the
// loaded revision. Attachment digests are retained, never re-read here: this
// research path does not inspect or authorize any resource attachment.
func (s Skill) researchMainCurrent() error {
	if s.snapshot != nil {
		now, err := Parse(s.snapshot)
		if err != nil || now.Version != s.Version {
			return ErrUnavailable
		}
		return nil
	}
	source, closeSource, err := s.resourceFS()
	if err != nil {
		return ErrUnavailable
	}
	defer closeSource()
	body, err := readSkill(source, "SKILL.md")
	if err != nil {
		return ErrUnavailable
	}
	descriptor, err := readSkill(source, "skill.yaml")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ErrUnavailable
	}
	if !bytes.Equal(descriptor, s.descriptor) {
		return ErrUnavailable
	}
	sum := sha256.New()
	_, _ = sum.Write([]byte(s.rootDir + "\x00"))
	_, _ = sum.Write(body)
	if s.descriptor != nil {
		fmt.Fprintf(sum, "\x00skill.yaml\x00%s\x00", s.dirName)
		_, _ = sum.Write(s.descriptor)
	}
	for _, name := range slices.Sorted(maps.Keys(s.resourceVersions)) {
		digest := s.resourceVersions[name]
		fmt.Fprintf(sum, "\x00%s\x00", name)
		_, _ = sum.Write(digest[:])
	}
	if hex.EncodeToString(sum.Sum(nil)) != s.Version {
		return ErrUnavailable
	}
	return nil
}

func (c *Catalog) ResearchRead(ctx context.Context, id string) (ResearchDocument, error) {
	var result ResearchDocument
	if c == nil {
		return result, recorderr.ErrNotFound
	}
	item, err := c.find(id)
	if err != nil {
		return result, err
	}
	policies, err := c.policies(ctx)
	if err != nil {
		return result, err
	}
	policy := storedPolicy(policies, id)
	view := c.view(item, policies)
	if !view.Available {
		return result, ErrUnavailable
	}
	if len(item.Body) > ResearchBodyLimit || !utf8.ValidString(item.Body) || strings.ContainsRune(item.Body, 0) {
		return result, ErrUnavailable
	}
	if err = item.researchMainCurrent(); err != nil {
		return result, err
	}
	digest := sha256.Sum256([]byte(item.Body))
	result = ResearchDocument{ResearchEntry: researchEntry(view), Body: item.Body, ResourcePaths: item.researchResourcePaths(), Use: ResearchUse{ID: id, Version: item.Version, Revision: policy.Revision, Scope: "instance", BodyDigest: hex.EncodeToString(digest[:])}}
	// Detect revocation/ABA during filesystem read before returning the body.
	if err = c.CheckResearchUses(ctx, []ResearchUse{result.Use}); err != nil {
		return ResearchDocument{}, err
	}
	return result, nil
}

func (c *Catalog) CheckResearchUses(ctx context.Context, uses []ResearchUse) error {
	if len(uses) == 0 {
		return nil
	}
	if c == nil {
		return ErrUnavailable
	}
	policies, err := c.policies(ctx)
	if err != nil {
		return err
	}
	return c.CheckResearchUsesWithPolicies(ctx, uses, policies)
}

// CheckResearchUsesWithPolicies allows a store to supply its own transaction's
// policy snapshot, avoiding another pool read while holding a write lease.
func (c *Catalog) CheckResearchUsesWithPolicies(ctx context.Context, uses []ResearchUse, policies map[string]Policy) error {
	if len(uses) == 0 {
		return nil
	}
	if c == nil {
		return ErrUnavailable
	}
	seen := map[string]bool{}
	total := 0
	for _, use := range uses {
		total += len(use.Resources)
	}
	if total > ResearchResourceCount {
		return ErrUnavailable
	}
	for _, use := range uses {
		if err := ctx.Err(); err != nil {
			return err
		}
		item, err := c.find(use.ID)
		policy := storedPolicy(policies, use.ID)
		if err != nil || seen[use.ID] || use.Scope != "instance" || use.Version == "" || use.Revision < 0 || use.Revision != policy.Revision || use.Version != item.Version || !item.permits(policy) || !c.baseAvailable(item, policies) {
			return ErrUnavailable
		}
		seen[use.ID] = true
		digest := sha256.Sum256([]byte(item.Body))
		if use.BodyDigest != hex.EncodeToString(digest[:]) {
			return ErrUnavailable
		}
		if err = item.researchMainCurrent(); err != nil {
			return err
		}
		if err = item.checkResearchResources(use.Resources); err != nil {
			return err
		}
	}
	return nil
}
