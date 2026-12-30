package tools

import (
	"testing"

	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestSearch(t *testing.T) {
	all := []data.Sticker{{ID: "a", Title: "高兴", Description: "笑眯眯的小狗"}, {ID: "b", Title: "开心", Description: "笑眯眯的猫", Favorite: true}}
	for q, want := range map[string]string{`{"query":"高兴小狗"}`: "a", `{"query":"笑眯眯 猫"}`: "b", `{"favorite":true}`: "b", `{"query":"没有这个","limit":1}`: "a"} {
		a, err := tool.DecodeArguments(q, 1024)
		if err != nil {
			t.Fatal(err)
		}
		got, err := search(all, a)
		if err != nil || len(got.Stickers) != 1 || got.Stickers[0].ID != want || (q == `{"query":"没有这个","limit":1}`) != (got.Note != "") {
			t.Fatal(err, got)
		}
	}
}
