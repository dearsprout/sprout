package editorial

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestStyleMeasuresVisibleCopyWithoutRejectingIt(t *testing.T) {
	u := FeedUnit{Title: "雨后：湿地", Body: "## 记录\n\n**白鹭**回到[湿地](https://press.example/a_(b))。\n\n- 一只\n- 两只", Category: "生态", Why: "鸟类", Sources: []FeedFiledSource{}, TimeSensitivity: "recent_90d"}
	a := measureStyle(u)
	if a.TitleChars != 5 || !a.TitleColon || a.BodyChars != utf8.RuneCountInString("记录白鹭回到湿地。一只两只") || a.BodyMDChars != utf8.RuneCountInString(u.Body) || a.Paragraphs != 3 || !a.List || !a.Bold || !a.Heading {
		t.Fatalf("%+v", a)
	}
	u.Body = "正文含有 `**原样**` 和 [地址](https://press.example/##)。\n同段换行。"
	if a := measureStyle(u); a.List || a.Bold || a.Heading || a.Paragraphs != 1 {
		t.Fatalf("%+v", a)
	}
	u.Body = strings.Repeat("文", 12000)
	if _, err := units(encoded(unitFile{[]FeedUnit{u}}), 1); err != nil {
		t.Fatal(err)
	}
	u.Body += "字"
	if _, err := units(encoded(unitFile{[]FeedUnit{u}}), 1); err == nil {
		t.Fatal("structural limit missing")
	}
}

func TestDraftAndTasteShareStyleAndMeasureLatestRevision(t *testing.T) {
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	ctx = promptdata.WithLookup(ctx, func(id string) (string, bool) {
		if id == "feed/taste-guide" {
			return "本轮短稿要求", true
		}
		return promptdata.Block(id), true
	})
	n := 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		n++
		c := llm.ToolCall{ID: fmt.Sprint(n), Name: "feed.finish_step", Arguments: `{"path":"/feed/writer-0/draft.json"}`}
		last := q.Messages[len(q.Messages)-1].Text()
		switch n {
		case 1:
			if !strings.Contains(last, `"style":"本轮短稿要求"`) {
				t.Fatal(last)
			}
			c.Arguments = `{"output":{"posts":[{"title":"湿地","body_md":"初稿","category":"生态","why_did_i_see_this":"候鸟","sources":[],"time_sensitivity":"recent_90d"}]}}`
		case 3:
			c.Name = "feed.update_draft"
			c.Arguments = `{"changes":{"body_md":"**来源已核**。"}}`
		case 5:
			if !strings.Contains(last, `"style":"本轮短稿要求"`) || !strings.Contains(last, `"post_index":0`) || !strings.Contains(last, `"body_chars":5`) || !strings.Contains(last, `"bold":true`) || !strings.Contains(last, "**来源已核**") {
				t.Fatal(last)
			}
			if slices.ContainsFunc(q.Tools, func(v llm.Tool) bool { return v.Name == "feed.read_file" }) {
				t.Fatal("read would consume the edit turn")
			}
		}
		return llm.Assistant("", c), nil
	})
	s := FeedStory{}
	if err := r.writeStory(ctx, "fixture", feeddata.Plan{Edition: &feeddata.Edition{}}, feeddata.LaneEdition, 0, &s); err != nil || n != 5 || s.Units[0].Body != "**来源已核**。" {
		t.Fatal(n, s, err)
	}
}

func TestEditorRepairsFlaggedCopyInOneTurn(t *testing.T) {
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	var candidates []candidate
	for i := range 8 {
		u := FeedUnit{Title: fmt.Sprintf("候鸟%d", i), Body: "## 报告\n\n[白鹭](https://press.example/a)\n\n**归来**", Category: "生态", Why: "候鸟", Sources: []FeedFiledSource{}, TimeSensitivity: "recent_90d"}
		candidates = append(candidates, candidate{ID: i, Unit: u})
	}
	n := 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		n++
		last := q.Messages[len(q.Messages)-1].Text()
		switch n {
		case 1:
			if strings.Count(last, `"style_audit"`) != 8 || strings.Count(last, `"paragraphs":2`) != 8 || !strings.Contains(last, `"heading":true`) {
				t.Fatal(last)
			}
			return llm.Assistant("", llm.ToolCall{ID: "select", Name: "feed.finish_step", Arguments: `{"output":{"selected":[3,1,0,7,5,4],"flags":[{"id":0,"defect":"简化标题"},{"id":3,"defect":"删小标题"},{"id":4,"defect":"补栏目签"},{"id":7,"defect":"压缩缘由"},{"id":5,"defect":"缩短标题"}]}}`}), nil
		case 2:
			var input struct {
				Repairs []candidateReview `json:"repairs"`
				Style   string
			}
			if len(q.Tools) != 1 || q.Tools[0].Name != "feed.update_draft" || !strings.Contains(q.System, "唯一的修改机会") || json.Unmarshal([]byte(last), &input) != nil || input.Style != promptdata.Block("feed/taste-guide") || len(input.Repairs) != 5 {
				t.Fatal(q.Tools, last)
			}
			if !strings.Contains(string(q.Tools[0].Parameters), `"required":["0","3","4","5","7"]`) || strings.Contains(string(q.Tools[0].Parameters), `"sources"`) {
				t.Fatal("wrong batch fields", string(q.Tools[0].Parameters))
			}
			for i, id := range []int{0, 3, 4, 7, 5} {
				v := input.Repairs[i]
				if v.ID != id || v.Defect == "" || v.Unit.Title != candidates[id].Unit.Title || !v.Audit.Bold {
					t.Fatal(v)
				}
			}
			return llm.Assistant("", llm.ToolCall{ID: "batch", Name: "feed.update_draft", Arguments: `{"changes":{"3":{"body_md":"[白鹭](https://press.example/a)归来。"},"0":{"title":"白鹭回到湿地"},"5":{"title":"湖畔白鹭"},"4":{"kicker":"雨后 清晨"},"7":{"why_did_i_see_this":"湿地观鸟"}}}`}), nil
		case 3:
			if len(q.Tools) != 1 || q.Tools[0].Name != "feed.finish_step" || strings.Contains(q.System, "唯一的修改机会") {
				t.Fatal(q.Tools, q.System)
			}
			return llm.Assistant("", llm.ToolCall{ID: "submit", Name: "feed.finish_step", Arguments: `{"path":"/feed/editor/draft.json"}`}), nil
		default:
			t.Fatal("unexpected inference", n)
			return llm.Message{}, nil
		}
	})
	for range 2 {
		got, err := r.editEdition(ctx, "fixture", feeddata.Plan{}, candidates)
		if err != nil || len(got) != 6 || got[0].Unit.Body != "[白鹭](https://press.example/a)归来。" || got[1].Unit.Title != "候鸟1" || got[2].Unit.Title != "白鹭回到湿地" || got[3].Unit.Why != "湿地观鸟" || got[4].Unit.Title != "湖畔白鹭" || got[5].Unit.Kicker != "雨后 清晨" || slices.ContainsFunc(got, func(c candidate) bool { return c.FlagUnchanged }) {
			t.Fatal(got, err)
		}
	}
}

func TestRepairKeepsLinksAndReportsUnchangedFlag(t *testing.T) {
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	u := FeedUnit{Title: "候鸟", Body: "[观察记录](https://press.example/a)", Category: "生态", Why: "候鸟", Sources: []FeedFiledSource{}, TimeSensitivity: "recent_90d"}
	n := 0
	r := deskService(func(q llm.Request) (llm.Message, error) {
		n++
		switch n {
		case 1:
			return llm.Assistant("", llm.ToolCall{ID: "select", Name: "feed.finish_step", Arguments: `{"output":{"selected":[0,1,2,3,4],"flags":[{"id":1,"defect":"压缩正文"},{"id":2,"defect":"标题"},{"id":3,"defect":"栏目签"},{"id":4,"defect":"缘由"}]}}`}), nil
		case 2:
			return llm.Assistant("", llm.ToolCall{ID: "batch", Name: "feed.update_draft", Arguments: `{"changes":{"0":{"title":"越界"},"1":{"body_md":"删掉引用"},"2":{"title":"雨后候鸟"},"3":{"kicker":"清晨","sources":[]}}}`}), nil
		default:
			return llm.Assistant("", llm.ToolCall{ID: "submit", Name: "feed.finish_step", Arguments: `{"path":"/feed/editor/draft.json"}`}), nil
		}
	})
	var candidates []candidate
	for i := range 5 {
		candidates = append(candidates, candidate{ID: i, Unit: u})
	}
	got, err := r.editEdition(ctx, "fixture", feeddata.Plan{}, candidates)
	if err != nil || n != 3 || len(got) != 5 || got[0].Unit.Title != u.Title || got[0].FlagUnchanged || got[1].Unit.Body != u.Body || !got[1].FlagUnchanged || got[2].Unit.Title != "雨后候鸟" || got[2].FlagUnchanged || got[3].Unit.Kicker != "" || !got[3].FlagUnchanged || !got[4].FlagUnchanged {
		t.Fatal(got, err)
	}
}
