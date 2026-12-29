package results

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func yes(b bool) *bool { return &b }

func example() *File {
	return &File{Schema: Schema, Planned: 5, Attempts: []Attempt{
		{Task: "t", Solution: "good", Attempt: 1, Verdict: "pass", Reason: "ok", Expect: "pass", AsExpected: yes(true), Tries: make([]Try, 2)},
		{Task: "t", Solution: "good", Attempt: 2, Verdict: "pass", Reason: "ok", Expect: "pass", AsExpected: yes(true), Tries: make([]Try, 1)},
		{Task: "t", Solution: "bad", Attempt: 1, Verdict: "pass", Reason: "ok", Detail: "a|b", Expect: "fail", ExpectReason: "wrong-answer", AsExpected: yes(false)},
		{Task: "t", Solution: "new", Attempt: 1, Verdict: "error", Reason: "grader-crashed"},
	}}
}

func TestSummaryAndTable(t *testing.T) {
	f := example()
	f.Count()
	if f.Summary != (Summary{Pass: 3, Error: 1, Unexpected: 1, Retried: 1}) {
		t.Errorf("%+v", f.Summary)
	}
	f.Interrupted = true
	var out bytes.Buffer
	f.Table(&out)
	for _, line := range []string{
		"| t | good | 2 of 2 pass | ok | yes | 0.0 |",
		`| t | bad | pass | ok (a\|b) | NO, should fail, wrong-answer | 0.0 |`,
		"| t | new | error | grader-crashed | - | 0.0 |",
		"4 of 5 attempts: 3 pass, 0 fail, 1 error. 1 unexpected, 1 retried.",
		"interrupted",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("%q is missing in\n%s", line, out.String())
		}
	}
}

func TestSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "results.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := example().Save(path); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
	if err != nil || len(f.Attempts) != 4 {
		t.Fatalf("%+v, %v", f, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Error("a temporary file was left behind")
	}
	if err := os.WriteFile(path, []byte(`{"schema":99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("read a file with an unknown format")
	}
}
