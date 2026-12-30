package browser

import "github.com/dearsprout/sprout/internal/shared/dom"

import (
	"context"
	"errors"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"testing"
)

type navigationTestStore struct {
	contract.Store
	allow bool
	err   error
}

func (s navigationTestStore) BrowserNavigationAllowed(context.Context, string, string, string, string) (bool, error) {
	return s.allow, s.err
}
func TestRedirectRechecksAuthorityBeforeObservation(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		allow bool
		deny  error
		want  error
	}{
		{"observe", true, nil, nil}, {"click", true, nil, contract.ErrStale}, {"observe", false, nil, contract.ErrBlocked}, {"observe", false, contract.ErrBlocked, contract.ErrBlocked},
	} {
		e := &originTestEngine{origin: "https://old.test", address: "https://new.test/path"}
		slot := &window{engine: e, approvedOrigin: "https://old.test"}
		m := &Manager{navigation: navigationTestStore{allow: tc.allow, err: tc.deny}}
		action := contract.Action{Kind: tc.kind, ApprovedOrigin: "https://old.test"}
		err := m.syncAssistantOrigin(t.Context(), contract.Run{}, slot, &action)
		if !errors.Is(err, tc.want) {
			t.Fatalf("%+v: %v", tc, err)
		}
		if !tc.allow && e.origin != "https://old.test" {
			t.Fatal("changed denied scope")
		}
		if tc.allow && slot.approvedOrigin != "https://new.test" {
			t.Fatal("lost authorized redirect")
		}
		var approval *contract.NavigationApproval
		if !tc.allow && tc.deny == nil && !errors.As(err, &approval) {
			t.Fatal("lost approval classification")
		}
		if tc.deny != nil && errors.As(err, &approval) {
			t.Fatal("explicit denial offered approval")
		}
	}
}

func TestReadOnlyNavigationDoesNotPoisonReport(t *testing.T) {
	nav := &contract.NavigationApproval{Origin: "https://news.example"}
	ordinary := contract.Action{Kind: "step", Step: &contract.Step{Kind: "press", Key: "Enter"}, OrdinaryOnly: true, ApprovedTarget: &dom.PreparedTarget{Evidence: dom.ActionEvidence{Classification: "ordinary"}}}
	if errors.Is(afterActionDispatch(ordinary, nav), contract.ErrOutcomeUnknown) {
		t.Fatal("read-only redirect marked unknown")
	}
	if !errors.Is(afterActionDispatch(ordinary, errors.Join(contract.ErrOutcomeUnknown, nav)), contract.ErrOutcomeUnknown) {
		t.Fatal("existing uncertainty erased")
	}
	sensitive := ordinary
	sensitive.OrdinaryOnly = false
	if !errors.Is(afterActionDispatch(sensitive, nav), contract.ErrOutcomeUnknown) {
		t.Fatal("unconfirmed side effect treated as read")
	}
}

type slowNavigationEngine struct {
	originTestEngine
	page contract.Page
}

func (e *slowNavigationEngine) Launch(context.Context) (contract.Engine, error) { return e, nil }

func (e *slowNavigationEngine) Navigate(context.Context, string) (contract.Page, error) {
	return e.page, context.DeadlineExceeded
}

func TestOpenReadDeadlineRequiresApprovedCommit(t *testing.T) {
	const origin = "https://first.test"
	for _, tc := range []struct {
		name string
		page contract.Page
		want error
	}{
		{"before commit", contract.Page{}, context.DeadlineExceeded},
		{"unconfirmed", contract.Page{URL: origin}, context.DeadlineExceeded},
		{"denied redirect", contract.Page{URL: "https://other.test/", Loading: true}, contract.ErrBlocked},
		{"approved", contract.Page{URL: origin + "/final", Loading: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			engine := &slowNavigationEngine{page: tc.page}
			manager := New(ctx, &originTestStore{}, engine)
			defer func() { cancel(); manager.Wait() }()
			result, err := manager.OpenApproved(ctx, "session", "", "window", "", origin+"/start", origin)
			if !errors.Is(err, tc.want) || engine.closed != (tc.want != nil) {
				t.Fatalf("closed=%v err=%v", engine.closed, err)
			}
			if tc.want == nil && (result.Run.Status != contract.Ready || result.Run.URL != tc.page.URL || result.Notice == "") {
				t.Fatalf("missing loading result: %+v", result)
			}
		})
	}
}
