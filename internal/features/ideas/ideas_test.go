package ideas

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestBuildReadingPlanSelectableItems(t *testing.T) {
	for _, tt := range []struct {
		name        string
		mode        string
		selected    []string
		disabled    []string
		headings    string
		tracker     bool
		wantInvalid bool
	}{
		{name: "full", mode: ideasdata.Full, headings: "四周计划/阅读记录/读后回顾", tracker: true},
		{name: "full skips tracker", mode: ideasdata.Full, disabled: []string{"reading-log"}, headings: "四周计划/读后回顾"},
		{name: "full keeps selectable tracker", mode: ideasdata.Full, disabled: []string{"weekly-plan", "reflection"}, headings: "阅读记录", tracker: true},
		{name: "selected in catalog order", mode: ideasdata.SelectedItems, selected: []string{"reflection", "weekly-plan"}, disabled: []string{"reading-log"}, headings: "四周计划/读后回顾"},
		{name: "selected tracker", mode: ideasdata.SelectedItems, selected: []string{"reading-log"}, headings: "阅读记录", tracker: true},
		{name: "disabled selected", mode: ideasdata.SelectedItems, selected: []string{"weekly-plan", "reading-log"}, disabled: []string{"reading-log"}, wantInvalid: true},
		{name: "unknown selected", mode: ideasdata.SelectedItems, selected: []string{"weekly-plan", "missing"}, wantInvalid: true},
		{name: "all disabled", mode: ideasdata.Full, disabled: []string{"weekly-plan", "reading-log", "reflection"}, wantInvalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			detail := readingIdea()
			for i := range detail.Items {
				if slices.Contains(tt.disabled, detail.Items[i].ID) {
					detail.Items[i].Selectable = false
				}
			}
			input, err := (ideasdata.ExecuteInput{Mode: tt.mode, ItemIDs: tt.selected}).Normalize()
			if err != nil {
				t.Fatal(err)
			}
			plan, err := buildReadingPlan(detail, input)
			if tt.wantInvalid {
				if !errors.Is(err, recorderr.ErrInvalid) || !reflect.DeepEqual(plan, ideasdata.Plan{}) {
					t.Fatalf("buildReadingPlan = %+v, %v; want no plan and ErrInvalid", plan, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if plan.Brief == nil || plan.Brief.Kind != "dynamic" || plan.FileBody != "" {
				t.Fatal(plan)
			}
			var headings []string
			for line := range strings.SplitSeq(plan.Brief.Materials, "\n") {
				if heading, ok := strings.CutPrefix(line, "## "); ok {
					headings = append(headings, heading)
				}
			}
			if strings.Join(headings, "/") != tt.headings || strings.Contains(plan.Brief.Materials, "templates/reading/") != tt.tracker {
				t.Fatalf("headings = %v, tracker = %v; want %q, %v", headings, strings.Contains(plan.Brief.Materials, "templates/reading/"), tt.headings, tt.tracker)
			}
		})
	}
}
