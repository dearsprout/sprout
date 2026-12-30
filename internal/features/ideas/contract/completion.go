package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// The audited in-memory publication is compared with the actual transaction
// readback, including the normalized dynamic state and server definition.
type IdeaPublication struct {
	Static      *appsdata.StaticPage
	Dynamic     *dynamicdata.Source
	Definition  *dynamicdata.Definition
	AuditDigest string
}

type CompletionCheck struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type IdeaCompletionReceipt struct {
	AuthoringDigest string            `json:"authoringDigest,omitempty"`
	SelectedClaims  []ReviewBinding   `json:"selectedClaims,omitempty"`
	Version         int               `json:"version"`
	AppID           string            `json:"appId"`
	SelectedItemIDs []string          `json:"selectedItemIds"`
	Checks          []CompletionCheck `json:"checks"`
	AuditDigest     string            `json:"auditDigest,omitempty"`
}

func CompletionDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func CompletionJSON(raw []byte) ([]byte, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func CompletionMismatch(kind string) error {
	return fmt.Errorf("%w: idea completion verification failed: %s", recorderr.ErrConflict, kind)
}

type CompletionReader interface {
	Identity() (string, string, error)
	Markdown(plan Plan) (string, string, string, string, int, error)
	Static() (appsdata.StaticPage, error)
	Dynamic(pub IdeaPublication) (dynamicdata.Source, dynamicdata.Definition, string, int64, bool, error)
	Counts() (int, int, int, int, error)
	Message(id, role, session string) (string, error)
}

// VerifyCompletion reads real transaction-visible product state, never the
// planned state alone. Nothing is published as completed until every readback
// matches the selected immutable build; an error rolls back this whole build.
func VerifyCompletion(reader CompletionReader, plan Plan, input ExecuteInput, execution Execution, pub IdeaPublication) (IdeaCompletionReceipt, error) {
	receipt := IdeaCompletionReceipt{Version: 1, AppID: execution.App.ID, SelectedItemIDs: slices.Clone(plan.SelectedItemIDs)}
	if len(receipt.SelectedItemIDs) == 0 {
		return receipt, CompletionMismatch("selected items")
	}
	selected := slices.Clone(receipt.SelectedItemIDs)
	slices.Sort(selected)
	if len(slices.Compact(slices.Clone(selected))) != len(selected) || (input.Mode == SelectedItems && !slices.Equal(selected, input.ItemIDs)) {
		return receipt, CompletionMismatch("selection scope")
	}
	if plan.Review != nil {
		receipt.AuthoringDigest = plan.Review.Digest
		for _, binding := range plan.Review.Bindings {
			if slices.Contains(selected, binding.ItemID) {
				receipt.SelectedClaims = append(receipt.SelectedClaims, binding)
			}
		}
		if len(receipt.SelectedClaims) != len(selected) {
			return receipt, CompletionMismatch("selected promise bindings")
		}
	}
	receipt.AuditDigest = pub.AuditDigest
	add := func(kind, name string, raw []byte) {
		receipt.Checks = append(receipt.Checks, CompletionCheck{Kind: kind, Name: name, Digest: CompletionDigest(raw)})
	}
	title, kind, err := reader.Identity()
	if err != nil {
		return receipt, err
	}
	if kind != "app" || title != plan.Idea.Title {
		return receipt, CompletionMismatch("app identity")
	}
	add("app", execution.App.ID, []byte(title))
	outputCount := 0
	if plan.FilePath != "" {
		path, body, artifactID, media, size, err := reader.Markdown(plan)
		if err != nil {
			return receipt, err
		}
		if path != plan.FilePath || body != plan.FileBody || len(body) == 0 || media != "text/markdown" || size != len([]byte(body)) {
			return receipt, CompletionMismatch("Markdown bytes or artifact")
		}
		add("markdown", path, []byte(body))
		add("artifact", artifactID, []byte(path+"\x00"+media))
		outputCount++
	}
	if pub.Static != nil {
		expected := *pub.Static
		actual, err := reader.Static()
		if err != nil {
			return receipt, err
		}
		if actual.Publication.PublishedAt.IsZero() {
			return receipt, CompletionMismatch("static publication")
		}
		actual.Publication.PublishedAt = expected.Publication.PublishedAt
		if !reflect.DeepEqual(actual.Publication, expected.Publication) || !maps.EqualFunc(actual.Files, expected.Files, bytes.Equal) {
			return receipt, CompletionMismatch("static resources")
		}
		names := make([]string, 0, len(actual.Files))
		for name := range actual.Files {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			add("static_resource", name, actual.Files[name])
		}
		outputCount++
	}
	if pub.Dynamic != nil {
		if pub.Definition == nil {
			return receipt, CompletionMismatch("dynamic definition")
		}
		actual, definition, version, revision, initialMatches, err := reader.Dynamic(pub)
		if err != nil {
			return receipt, err
		}
		if version != pub.Dynamic.Version() || revision != 1 || actual.Title != pub.Dynamic.Title || actual.HTML != pub.Dynamic.HTML || actual.Program != pub.Dynamic.Program || !reflect.DeepEqual(definition, *pub.Definition) || !initialMatches {
			return receipt, CompletionMismatch("dynamic publication or initial state")
		}
		initial, err := CompletionJSON(actual.InitialState)
		if err != nil {
			return receipt, err
		}
		def, err := json.Marshal(definition)
		if err != nil {
			return receipt, err
		}
		add("dynamic_html", version, []byte(actual.HTML))
		add("dynamic_program", version, []byte(actual.Program))
		add("dynamic_initial_state", version, initial)
		add("dynamic_definition", version, def)
		outputCount++
	}
	if outputCount == 0 {
		return receipt, CompletionMismatch("missing deliverable")
	}
	// A selected build may not quietly publish extra documents or another
	// surface. These are all the durable output kinds this local builder owns.
	files, artifacts, statics, dynamics, err := reader.Counts()
	if err != nil {
		return receipt, err
	}
	wantFile, wantStatic, wantDynamic := 0, 0, 0
	if plan.FilePath != "" {
		wantFile = 1
	}
	if pub.Static != nil {
		wantStatic = 2
	}
	if pub.Dynamic != nil {
		wantDynamic = 1
	}
	if files != wantFile || artifacts != wantFile || statics != wantStatic || dynamics != wantDynamic {
		return receipt, CompletionMismatch("unexpected deliverable outside selection")
	}
	for _, message := range []struct{ id, role string }{{execution.UserMessageID, "user"}, {execution.AssistantMessageID, "assistant"}} {
		body, err := reader.Message(message.id, message.role, input.SessionID)
		if err != nil {
			return receipt, err
		}
		if body == "" {
			return receipt, CompletionMismatch("completion message")
		}
		add("message", message.id, []byte(body))
	}
	return receipt, nil
}
