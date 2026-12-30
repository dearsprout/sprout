package tools

import (
	"context"
	"slices"
	"strings"
	"testing"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type buildStore struct{ fallbackDelegationStore }

func (*buildStore) ActiveAppTitles(context.Context) ([]appsdata.AppTitle, error) {
	return nil, nil
}

func (*buildStore) SubmitAppBuild(context.Context, workdata.Work, string, appsdata.Brief, func(workdata.Work, workdata.Submission, *workdata.Work) (workdata.Submission, error)) (appsdata.BuildReceipt, error) {
	return appsdata.BuildReceipt{Accepted: true}, nil
}

func (*buildStore) AppBuildReceipt(context.Context, workdata.Work, string) (appsdata.BuildReceipt, bool, error) {
	return appsdata.BuildReceipt{}, false, nil
}

func TestAppBuildDiscovery(t *testing.T) {
	r := New(&buildStore{}, nil, nil, nil, nil, nil)
	for _, kind := range []string{"chat", "subagent"} {
		w := workdata.Work{Submission: workdata.Submission{Kind: kind}}
		var apps []string
		for _, tool := range r.Specs(t.Context(), w) {
			if tool.Name == "app.build" || tool.Name == "app.list" || strings.HasPrefix(tool.Name, "app_builder.") {
				apps = append(apps, tool.Name)
			}
		}
		slices.Sort(apps)
		if kind == "chat" && !slices.ContainsFunc(r.Namespaces(t.Context(), w), func(ns assistantdata.Namespace) bool {
			return ns.Name == "app" && slices.Equal(ns.Tools, apps)
		}) {
			t.Fatal("应用命名空间没有列出全部可用工具")
		}
		if kind == "chat" && !slices.Equal(apps, []string{"app.build", "app.list"}) || kind == "subagent" && len(apps) > 0 {
			t.Fatalf("%s: %v", kind, apps)
		}
	}
}
