package ideas

import (
	"context"
	"fmt"
	"slices"
	"strings"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const (
	StaticBuild  = "static_page"
	DynamicBuild = "dynamic_page"
)

// Capabilities describes only shipped local executors, not configured external
// accounts or the full tool catalogue. No private data is needed to obtain it.
func Capabilities() []ideasdata.Capability {
	return []ideasdata.Capability{
		{Kind: "markdown", Action: "Create an editable document from prepared sections", Available: true, Activation: "explicit selected-items confirmation", Boundary: "No external research or actions"},
		{Kind: StaticBuild, Action: "Build a static page from confirmed items", Available: true, Activation: "explicit selected-items confirmation", Boundary: "Background build using only supplied materials; no persistent state or external actions"},
		{Kind: DynamicBuild, Action: "Build an interactive app with local saved state", Available: true, Activation: "explicit selected-items confirmation", Boundary: "Background build using only supplied materials; no network, files, connectors, assistant or schedule grants"},
	}
}

func PreparationContract(ctx context.Context) string {
	return preparationContract(ctx)
}

func validateProposalContent(detail ideasdata.Detail, sections map[string]string, build *ideasdata.BuildSpec) error {
	if build == nil {
		return validatePreparedDetail(detail, sections)
	}
	if len(sections) != 0 || build.Version != 1 {
		return fmt.Errorf("%w: typed ideas need version 1 and no Markdown sections", recorderr.ErrInvalid)
	}
	switch build.Kind {
	case StaticBuild, DynamicBuild:
		if !appsdata.ValidText(detail.Title, 100) {
			return fmt.Errorf("%w: invalid app brief", recorderr.ErrInvalid)
		}
		return validatePreparedDetail(detail, build.Materials)
	default:
		return fmt.Errorf("%w: unsupported idea build kind", recorderr.ErrInvalid)
	}
}

// PrepareBuild scopes the immutable materials before any background work exists.
func PrepareBuild(_ context.Context, detail ideasdata.Detail, sections map[string]string, build *ideasdata.BuildSpec, input ideasdata.ExecuteInput) (ideasdata.Plan, error) {
	if build == nil {
		return BuildPrepared(detail, sections, input)
	}
	return prepareApp(detail, sections, build, input)
}

func prepareApp(detail ideasdata.Detail, sections map[string]string, build *ideasdata.BuildSpec, input ideasdata.ExecuteInput) (ideasdata.Plan, error) {
	if err := validateProposalContent(detail, sections, build); err != nil {
		return ideasdata.Plan{}, err
	}
	input, err := input.Normalize()
	if err != nil {
		return ideasdata.Plan{}, err
	}
	selected := make([]ideasdata.Item, 0, len(detail.Items))
	for _, item := range detail.Items {
		if item.Selectable && (input.Mode == ideasdata.Full || slices.Contains(input.ItemIDs, item.ID)) {
			selected = append(selected, item)
		}
	}
	if len(selected) == 0 || (input.Mode == ideasdata.SelectedItems && len(selected) != len(input.ItemIDs)) {
		return ideasdata.Plan{}, fmt.Errorf("%w: item is unavailable for this idea", recorderr.ErrInvalid)
	}
	plan := ideasdata.Plan{Idea: selectedSummary(detail, input)}
	for _, item := range selected {
		plan.SelectedItemIDs = append(plan.SelectedItemIDs, item.ID)
	}
	kind, label := "static", "静态页面"
	if build.Kind == DynamicBuild {
		kind, label = "dynamic", "可保存数据的交互应用"
	}
	var request, materials strings.Builder
	fmt.Fprintf(&request, "请用所附资料搭建%s「%s」。\n%s\n%s：%s\n只制作我选中的条目：", label, detail.Title, detail.Summary.Summary, detail.Preview.Title, detail.Preview.Description)
	for _, item := range selected {
		fmt.Fprintf(&request, "\n- %s：%s", item.Title, item.Summary)
		fmt.Fprintf(&materials, "## %s\n%s\n\n", item.Title, build.Materials[item.ID])
	}
	plan.Brief = &appsdata.Brief{Title: detail.Title, Kind: kind, Request: request.String(), Materials: materials.String()}
	return plan, nil
}
