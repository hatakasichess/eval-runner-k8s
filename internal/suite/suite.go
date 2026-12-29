// Package suite reads and checks the file that describes what to grade.
package suite

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"
)

// Suite is a list of tasks and the solutions to grade with them.
type Suite struct {
	Name      string     `json:"name"`
	Tasks     []Task     `json:"tasks"`
	Solutions []Solution `json:"solutions"`

	dir string // folder of the suite file; all relative paths start here
}

// Task has two steps. They run in different containers, one after the other.
//
// Run is the only step that sees the solution, and nothing in it is trusted. Grade sees what Run printed and
// the hidden files of the task, and it alone writes the report.
type Task struct {
	Name  string `json:"name"`
	Run   Run    `json:"run"`
	Grade Grade  `json:"grade"`
}

// Run executes the solution.
type Run struct {
	Step
	// SolutionPath is where the files of the solution appear.
	SolutionPath string `json:"solutionPath,omitempty"`
	// Scratch is the size of /tmp, the only place besides the output that the solution can write to.
	Scratch string `json:"scratch,omitempty"`
	// MaxOutputBytes limits standard output and standard error, each on its own.
	MaxOutputBytes int64 `json:"maxOutputBytes,omitempty"`
}

// Grade reads the output of Run and writes the report.
type Grade struct {
	Step
}

// Step is what both steps have in common.
type Step struct {
	Image   string   `json:"image"`
	Command []string `json:"command"`
	Workdir string   `json:"workdir,omitempty"`
	// Files maps a folder in the container to a folder next to the suite file.
	Files   map[string]string `json:"files,omitempty"`
	Seconds int64             `json:"seconds,omitempty"`
	CPU     string            `json:"cpu,omitempty"`
	Memory  string            `json:"memory,omitempty"`
}

// Solution is a folder with the files that an agent wrote.
type Solution struct {
	Task string `json:"task"`
	Name string `json:"name"`
	Dir  string `json:"dir"`
	// Expect is the known verdict, "pass" or "fail". It is only compared with the result, after grading.
	Expect string `json:"expect,omitempty"`
	// ExpectReason is the known reason of the verdict.
	ExpectReason string `json:"expectReason,omitempty"`
}

const (
	defaultSolutionPath = "/solution"
	defaultScratch      = "16Mi"
	defaultMaxOutput    = 1_000_000
	defaultSeconds      = 60
	defaultCPU          = "1"
	defaultMemory       = "256Mi"

	maxSeconds   = 3600
	maxMaxOutput = 64 << 20
)

var nameRule = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,61}[a-z0-9])?$`)

// reserved are the folders that the runner itself mounts.
var reserved = []string{"/evr", "/out", "/report", "/tmp", "/dev", "/proc", "/sys", "/etc"}

// Load reads a suite file, fills in the defaults and reports every problem at once.
func Load(file string) (*Suite, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var s Suite
	// Strict: a misspelt limit must not turn into the default one.
	if err := yaml.UnmarshalStrict(data, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	s.dir = filepath.Dir(file)
	s.setDefaults()
	if err := s.check(); err != nil {
		return nil, fmt.Errorf("%s:\n%w", file, err)
	}
	return &s, nil
}

// Task finds a task by its name.
func (s *Suite) Task(name string) (Task, bool) {
	for _, t := range s.Tasks {
		if t.Name == name {
			return t, true
		}
	}
	return Task{}, false
}

// Path turns a path from the suite file into one that can be opened.
func (s *Suite) Path(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(s.dir, filepath.FromSlash(p))
}

func (s *Suite) setDefaults() {
	for i := range s.Tasks {
		t := &s.Tasks[i]
		t.Run.setDefaults()
		t.Grade.setDefaults()
		if t.Run.SolutionPath == "" {
			t.Run.SolutionPath = defaultSolutionPath
		}
		if t.Run.Scratch == "" {
			t.Run.Scratch = defaultScratch
		}
		if t.Run.MaxOutputBytes == 0 {
			t.Run.MaxOutputBytes = defaultMaxOutput
		}
	}
}

func (s *Step) setDefaults() {
	if s.Seconds == 0 {
		s.Seconds = defaultSeconds
	}
	if s.CPU == "" {
		s.CPU = defaultCPU
	}
	if s.Memory == "" {
		s.Memory = defaultMemory
	}
}

func (s *Suite) check() error {
	var problems []error
	add := func(format string, args ...any) { problems = append(problems, fmt.Errorf("  "+format, args...)) }

	if !nameRule.MatchString(s.Name) {
		add("name %q: use lower-case letters, digits, dots and dashes", s.Name)
	}
	if len(s.Tasks) == 0 {
		add("there are no tasks")
	}
	if len(s.Solutions) == 0 {
		add("there are no solutions")
	}

	tasks := map[string]bool{}
	for _, t := range s.Tasks {
		if !nameRule.MatchString(t.Name) {
			add("task name %q: use lower-case letters, digits, dots and dashes", t.Name)
		}
		if tasks[t.Name] {
			add("task %s is there twice", t.Name)
		}
		tasks[t.Name] = true

		runMounts := []string{t.Run.SolutionPath}
		for target := range t.Run.Files {
			runMounts = append(runMounts, target)
		}
		for _, err := range checkMounts(runMounts) {
			add("task %s, run: %w", t.Name, err)
		}
		gradeMounts := []string{}
		for target := range t.Grade.Files {
			gradeMounts = append(gradeMounts, target)
		}
		for _, err := range checkMounts(gradeMounts) {
			add("task %s, grade: %w", t.Name, err)
		}
		for _, err := range s.checkStep(t.Run.Step) {
			add("task %s, run: %w", t.Name, err)
		}
		for _, err := range s.checkStep(t.Grade.Step) {
			add("task %s, grade: %w", t.Name, err)
		}
		if err := checkQuantity("scratch", t.Run.Scratch); err != nil {
			add("task %s, run: %w", t.Name, err)
		}
		if t.Run.MaxOutputBytes < 0 || t.Run.MaxOutputBytes > maxMaxOutput {
			add("task %s, run: maxOutputBytes must be between 1 and %d", t.Name, maxMaxOutput)
		}
	}

	solutions := map[string]bool{}
	for _, sol := range s.Solutions {
		id := sol.Task + "/" + sol.Name
		if !nameRule.MatchString(sol.Name) {
			add("solution name %q: use lower-case letters, digits, dots and dashes", sol.Name)
		}
		if !tasks[sol.Task] {
			add("solution %s: there is no task %q", sol.Name, sol.Task)
		}
		if solutions[id] {
			add("solution %s is there twice", id)
		}
		solutions[id] = true
		if err := s.checkDir(sol.Dir); err != nil {
			add("solution %s: %w", id, err)
		}
		if sol.Expect != "" && sol.Expect != "pass" && sol.Expect != "fail" {
			add("solution %s: expect must be pass or fail, not %q", id, sol.Expect)
		}
		if sol.ExpectReason != "" && sol.Expect == "" {
			add("solution %s: expectReason needs expect", id)
		}
	}
	return errors.Join(problems...)
}

func (s *Suite) checkStep(step Step) []error {
	var problems []error
	if step.Image == "" {
		problems = append(problems, errors.New("image is missing"))
	}
	if len(step.Command) == 0 {
		problems = append(problems, errors.New("command is missing"))
	}
	if step.Seconds < 0 || step.Seconds > maxSeconds {
		problems = append(problems, fmt.Errorf("seconds must be between 1 and %d", maxSeconds))
	}
	if err := checkQuantity("cpu", step.CPU); err != nil {
		problems = append(problems, err)
	}
	if err := checkQuantity("memory", step.Memory); err != nil {
		problems = append(problems, err)
	}
	for target, dir := range step.Files {
		if err := s.checkDir(dir); err != nil {
			problems = append(problems, fmt.Errorf("files for %s: %w", target, err))
		}
	}
	return problems
}

func (s *Suite) checkDir(dir string) error {
	if dir == "" {
		return errors.New("the folder is missing")
	}
	info, err := os.Stat(s.Path(dir))
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	return nil
}

func checkQuantity(name, value string) error {
	q, err := resource.ParseQuantity(value)
	if err != nil {
		return fmt.Errorf("%s %q: %w", name, value, err)
	}
	if q.Sign() <= 0 {
		return fmt.Errorf("%s must be more than 0", name)
	}
	return nil
}

func checkMounts(targets []string) []error {
	var problems []error
	for i, target := range targets {
		if !path.IsAbs(target) || path.Clean(target) != target || target == "/" {
			problems = append(problems, fmt.Errorf("%q must be an absolute path such as /judge", target))
			continue
		}
		for _, r := range reserved {
			if within(target, r) {
				problems = append(problems, fmt.Errorf("%s is used by the runner", target))
			}
		}
		for j, other := range targets {
			if i != j && within(target, other) {
				problems = append(problems, fmt.Errorf("%s is inside %s", target, other))
			}
		}
	}
	return problems
}

func within(p, parent string) bool {
	return p == parent || strings.HasPrefix(p, parent+"/")
}
