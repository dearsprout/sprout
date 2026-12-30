package servicelogs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	p "github.com/dearsprout/sprout/internal/features/process/contract"
)

func fixture(t *testing.T) (Reader, func(string, string)) {
	t.Helper()
	home := t.TempDir()
	return Reader{Home: home, AuditDir: "logs/security"}, func(name, text string) {
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
}
func TestLogs(t *testing.T) {
	r, write := fixture(t)
	start := time.Date(2026, 9, 12, 11, 30, 0, 0, time.Local)
	write("daemon.log", `2026/09/12 11:29:59 INFO excluded
2026/09/12 11:30:00 WARN [a.*] call_id=alpha work_id=beta session_id=gamma Authorization="Bearer HIDDEN" url=https://example.org/page?trace=HIDDEN
stack:
  frame1 password=HIDDEN
2026/09/12 11:30:01 INFO missing literal
2026/09/12 11:30:02 WARN [a.*] call_id=alpha2
2026/09/12 11:30:03 WARN [a.*] call_id=alpha work_id=beta session_id=gamma
2026/09/12 11:30:04 WARN pending`)
	query := p.LogQuery{Source: "daemon", Start: start, End: start.Add(10 * time.Second), Limit: 50, CallID: "alpha", WorkID: "beta", SessionID: "gamma", Level: "WARN", Keyword: "[a.*]"}
	page, err := r.Read(t.Context(), query)
	if err != nil || len(page.Records) != 2 || page.Truncated || !page.ScanIncomplete || !page.Records[0].Time.Equal(start) || !strings.Contains(page.Records[0].Text, "frame1") || strings.Contains(page.Records[0].Text, "HIDDEN") {
		t.Fatal(page, err)
	}
	query.Limit = 1
	page, err = r.Read(t.Context(), query)
	if err != nil || len(page.Records) != 1 || !page.Records[0].Time.Equal(start.Add(3*time.Second)) || !page.Truncated {
		t.Fatal(page, err)
	}
	write("daemon.log", "2026/09/12 11:30:01 INFO "+strings.Repeat("x", maxRead+1)+"\n2026/09/12 11:30:03 INFO complete\n")
	page, err = r.Read(t.Context(), p.LogQuery{Source: "daemon", Limit: 10})
	if err != nil || len(page.Records) != 1 || page.Truncated || !page.ScanIncomplete || page.Records[0].Text != "complete" {
		t.Fatal("lost tail", err)
	}
	write("daemon.log", strings.Repeat("2026/09/12 11:30:00 INFO "+strings.Repeat("字", 500)+"\n", 150))
	page, err = r.Read(t.Context(), p.LogQuery{Source: "daemon", Limit: 200})
	b, _ := json.Marshal(page)
	if err != nil || !page.Truncated || len(b) > maxReturn {
		t.Fatal(len(b), err)
	}
}
func TestAuditDays(t *testing.T) {
	r, write := fixture(t)
	start := time.Date(2026, 9, 10, 23, 59, 59, 0, time.UTC)
	for i := range 2 {
		at := start.Add(time.Duration(i) * time.Second)
		write("logs/security/audit-"+at.Format(time.DateOnly)+".jsonl", fmt.Sprintf(`{"time":%q,"level":"INFO","work_id":"w","nested":{"authorization":"HIDDEN"},"msg":"x%d"}`+"\n", at.Format(time.RFC3339), i))
	}
	page, err := r.Read(t.Context(), p.LogQuery{Source: "audit", Limit: 3, Start: start, End: start.Add(time.Second), WorkID: "w"})
	if err != nil || len(page.Records) != 2 || !page.Records[0].Time.Equal(start) || page.Truncated || strings.Contains(page.Records[1].Text, "HIDDEN") {
		t.Fatal(page, err)
	}
}
func TestLogLinks(t *testing.T) {
	r, write := fixture(t)
	write("private/key", "data")
	for _, name := range []string{"daemon.log", "logs"} {
		if err := os.Symlink(filepath.Join(r.Home, "private"), filepath.Join(r.Home, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []string{"daemon", "audit", "private/key"} {
		if _, err := r.Read(t.Context(), p.LogQuery{Source: source, Limit: 20}); err == nil {
			t.Fatal("accepted link or unknown source")
		}
	}
}
func TestLogSnapshotDuringAppend(t *testing.T) {
	r, write := fixture(t)
	write("daemon.log", "2026/09/12 11:30:01 INFO first\n2026/09/12 11:30:02 INFO second\n")
	f, err := r.open("daemon.log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	appender, err := os.OpenFile(filepath.Join(r.Home, "daemon.log"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer appender.Close()
	budget, n := maxRead, 0
	full, err := reverse(t.Context(), f, &budget, "daemon", func(string) bool {
		n++
		_, e := appender.WriteString("2026/09/12 11:30:03 WARN later\n")
		return e == nil
	})
	if err != nil || !full || n != 2 {
		t.Fatal(err, full, n)
	}
}

func TestEmptyLogRangeAndScanCoverage(t *testing.T) {
	r, write := fixture(t)
	start := time.Date(2026, 12, 24, 20, 45, 0, 0, time.Local)
	q := p.LogQuery{Source: "daemon", Limit: 50, WorkID: "absent", Start: start, End: start.Add(5 * time.Minute)}
	for _, tail := range []string{"", "unfinished", strings.Repeat("x", maxRead+1)} {
		write("daemon.log", "2026/12/24 20:47:00 INFO nothing work_id=other\n"+tail)
		page, err := r.Read(t.Context(), q)
		if err != nil || len(page.Records) != 0 || page.Truncated || page.ScanIncomplete != (tail != "") || !strings.Contains(page.Message, start.Format(time.RFC3339)) || !page.End.Equal(q.End) {
			t.Fatalf("%+v %v", page, err)
		}
	}
}
