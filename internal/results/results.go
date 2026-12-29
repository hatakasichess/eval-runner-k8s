// Package results is the file that a run leaves behind, and the table made from it.
package results

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Schema is the version of the format of the file.
const Schema = 1

// File is everything about one run.
type File struct {
	Schema      int       `json:"schema"`
	Tool        string    `json:"tool"`
	RunID       string    `json:"runId"`
	Suite       string    `json:"suite"`
	Started     time.Time `json:"started"`
	Finished    time.Time `json:"finished"`
	Seconds     float64   `json:"seconds"`
	Interrupted bool      `json:"interrupted"`
	Settings    Settings  `json:"settings"`
	Cluster     Cluster   `json:"cluster"`
	Planned     int       `json:"planned"` // attempts that the run should have
	Attempts    []Attempt `json:"attempts"`
	Summary     Summary   `json:"summary"`
}

// Settings are the options of the run.
type Settings struct {
	Attempts int `json:"attempts"`
	Parallel int `json:"parallel"`
	Retries  int `json:"retries"`
}

// Cluster describes where the run took place.
type Cluster struct {
	Kubernetes string `json:"kubernetes"`
	Runtime    string `json:"runtime,omitempty"`
	Kernel     string `json:"kernel,omitempty"`
}

// Attempt is one solution, graded once.
type Attempt struct {
	Task         string            `json:"task"`
	Solution     string            `json:"solution"`
	Attempt      int               `json:"attempt"`
	Verdict      string            `json:"verdict"`
	Reason       string            `json:"reason"`
	Detail       string            `json:"detail,omitempty"`
	Tests        map[string]string `json:"tests,omitempty"`
	Expect       string            `json:"expect,omitempty"`
	ExpectReason string            `json:"expectReason,omitempty"`
	AsExpected   *bool             `json:"asExpected,omitempty"` // missing if nothing was expected
	InputSHA256  string            `json:"inputSha256"`          // of all files that went into the pod
	Seconds      float64           `json:"seconds"`
	Tries        []Try             `json:"tries"`
}

// Try is one pod. An attempt has more than one only after a problem of the infrastructure.
type Try struct {
	Try     int             `json:"try"`
	Verdict string          `json:"verdict"`
	Reason  string          `json:"reason"`
	Detail  string          `json:"detail,omitempty"`
	Retried bool            `json:"retried,omitempty"`
	Pod     string          `json:"pod,omitempty"`
	Node    string          `json:"node,omitempty"`
	Seconds float64         `json:"seconds"`
	Steps   map[string]Step `json:"steps,omitempty"`
}

// Step is one container of the pod. The times come from Kubernetes and are rounded to seconds.
type Step struct {
	ImageID  string  `json:"imageId,omitempty"`
	ExitCode int32   `json:"exitCode"`
	Reason   string  `json:"reason,omitempty"`
	Seconds  float64 `json:"seconds"`
}

// Summary counts the attempts.
type Summary struct {
	Pass       int `json:"pass"`
	Fail       int `json:"fail"`
	Error      int `json:"error"`
	Unexpected int `json:"unexpected"`
	Retried    int `json:"retried"` // attempts with more than one try
}

// Count fills in the summary.
func (f *File) Count() {
	f.Summary = Summary{}
	for _, a := range f.Attempts {
		switch a.Verdict {
		case "pass":
			f.Summary.Pass++
		case "fail":
			f.Summary.Fail++
		default:
			f.Summary.Error++
		}
		if a.AsExpected != nil && !*a.AsExpected {
			f.Summary.Unexpected++
		}
		if len(a.Tries) > 1 {
			f.Summary.Retried++
		}
	}
}

// Save replaces the file in one step, so that a reader never sees half of it.
func (f *File) Save(path string) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".results-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	_, err = temporary.Write(append(data, '\n'))
	if closed := temporary.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(temporary.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

// Load reads a file of an earlier run.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Schema != Schema {
		return nil, fmt.Errorf("%s has the format %d, this program reads %d", path, f.Schema, Schema)
	}
	return &f, nil
}

type row struct {
	task, solution          string
	pass, fail, error, runs int
	reasons                 []string
	expect                  string
	unexpected              bool
	seconds                 float64
}

// Table prints one line per solution, as Markdown.
func (f *File) Table(w io.Writer) {
	var rows []*row
	index := map[string]*row{}
	for _, a := range f.Attempts {
		key := a.Task + "/" + a.Solution
		r := index[key]
		if r == nil {
			r = &row{task: a.Task, solution: a.Solution, expect: a.Expect}
			if a.ExpectReason != "" {
				r.expect += ", " + a.ExpectReason
			}
			index[key] = r
			rows = append(rows, r)
		}
		r.runs++
		r.seconds += a.Seconds
		switch a.Verdict {
		case "pass":
			r.pass++
		case "fail":
			r.fail++
		default:
			r.error++
		}
		reason := a.Reason
		if a.Detail != "" {
			reason += " (" + a.Detail + ")"
		}
		if !contains(r.reasons, reason) {
			r.reasons = append(r.reasons, reason)
		}
		if a.AsExpected != nil && !*a.AsExpected {
			r.unexpected = true
		}
	}

	fmt.Fprintln(w, "| Task | Solution | Verdict | Reason | As expected | Seconds |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|")
	for _, r := range rows {
		expected := "-"
		if r.expect != "" {
			expected = "yes"
		}
		if r.unexpected {
			expected = "NO, should " + r.expect
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %.1f |\n", r.task, r.solution, r.verdict(),
			strings.ReplaceAll(strings.Join(r.reasons, "; "), "|", "\\|"), expected, r.seconds/float64(r.runs))
	}
	s := f.Summary
	fmt.Fprintf(w, "\n%d of %d attempts: %d pass, %d fail, %d error. %d unexpected, %d retried. %.0f seconds.\n",
		len(f.Attempts), f.Planned, s.Pass, s.Fail, s.Error, s.Unexpected, s.Retried, f.Seconds)
	if f.Interrupted {
		fmt.Fprintln(w, "The run was interrupted.")
	}
}

func (r *row) verdict() string {
	if r.runs == 1 {
		switch {
		case r.pass == 1:
			return "pass"
		case r.fail == 1:
			return "fail"
		}
		return "error"
	}
	text := fmt.Sprintf("%d of %d pass", r.pass, r.runs)
	if r.error > 0 {
		text += fmt.Sprintf(", %d error", r.error)
	}
	return text
}

func contains(list []string, text string) bool {
	for _, item := range list {
		if item == text {
			return true
		}
	}
	return false
}
