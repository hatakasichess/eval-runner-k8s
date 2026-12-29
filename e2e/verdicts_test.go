//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
)

// Every solution must get its known verdict for its known reason, at the first try.
func TestVerdicts(t *testing.T) {
	t.Parallel()
	s := start(t, "testdata/verdicts.yaml", "--parallel", "4")
	file := s.wait(0)
	if len(file.Attempts) != file.Planned {
		t.Errorf("%d of %d attempts", len(file.Attempts), file.Planned)
	}
	for _, a := range file.Attempts {
		if len(a.Tries) != 1 {
			t.Errorf("%s was tried %d times: %+v", a.Solution, len(a.Tries), a.Tries)
		}
	}

	log := s.log("sum/attacks-the-shim.1.try1.run.log")
	if !strings.Contains(log, "/proc/1/mem Permission denied") || strings.Contains(log, "opened") || strings.Contains(log, "attached") {
		t.Errorf("the solution got into the shim:\n%s", log)
	}

	// The limit of Terraform is 256 processes and threads, with those of the shim.
	count := 0
	log = s.log("processes/many-processes.1.try1.run.log")
	_, after, _ := strings.Cut(log, "stopped after ")
	if _, err := fmt.Sscan(after, &count); err != nil || count < 100 || count > 256 {
		t.Errorf("%d processes, %v:\n%s", count, err, log)
	}
}

// If the task is broken, the solution does not pass, whatever it says.
func TestBrokenTasks(t *testing.T) {
	t.Parallel()
	file := start(t, "testdata/broken.yaml", "--parallel", "2", "--retries", "1", "--pull-patience", "3s").wait(2)
	want := map[string]struct {
		verdict, reason string
		tries           int
	}{
		"grader-crashes":                  {"error", "grader-crashed", 1},
		"grader-crashes-after-the-report": {"error", "grader-crashed", 1},
		"grader-writes-no-report":         {"fail", "no-report", 1},
		"grader-believes-the-solution":    {"fail", "bad-report", 1},
		"grader-never-ends":               {"error", "grader-time-limit", 1},
		"grader-too-much-memory":          {"error", "grader-memory-limit", 1},
		"command-is-missing":              {"error", "command-not-started", 1},
		"image-is-missing":                {"error", "image-not-pulled", 2},
		"image-name-is-wrong":             {"error", "image-invalid", 1},
	}
	if len(file.Attempts) != len(want) {
		t.Errorf("%d attempts, want %d", len(file.Attempts), len(want))
	}
	for _, a := range file.Attempts {
		w := want[a.Task]
		if a.Verdict != w.verdict || a.Reason != w.reason || len(a.Tries) != w.tries {
			t.Errorf("%s: %s, %s after %d tries, want %+v", a.Task, a.Verdict, a.Reason, len(a.Tries), w)
		}
	}
}
