package suite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `
name: demo
tasks:
  - name: add
    run:
      image: python:3.13-slim
      command: [python, /judge/driver.py]
      files: {/judge: judge}
    grade:
      image: python:3.13-slim
      command: [python, /grader/grade.py]
      files: {/grader: grader}
      seconds: 5
solutions:
  - {task: add, name: valid, dir: valid, expect: pass}
`

func load(t *testing.T, text string) (*Suite, error) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"judge", "grader", "valid"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "suite.yaml")
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(file)
}

func TestDefaults(t *testing.T) {
	s, err := load(t, good)
	if err != nil {
		t.Fatal(err)
	}
	task, found := s.Task("add")
	if !found {
		t.Fatal("the task is missing")
	}
	if task.Run.Seconds != 60 || task.Run.Memory != "256Mi" || task.Run.SolutionPath != "/solution" || task.Run.Scratch != "16Mi" {
		t.Errorf("wrong defaults: %+v", task.Run)
	}
	if task.Grade.Seconds != 5 {
		t.Errorf("a value from the file was replaced: %d", task.Grade.Seconds)
	}
	if _, found := s.Task("other"); found {
		t.Error("found a task that does not exist")
	}
}

func TestProblems(t *testing.T) {
	for name, c := range map[string]struct{ old, new, want string }{
		"misspelt key":         {"seconds: 5", "secnods: 5", "secnods"},
		"no image":             {"image: python:3.13-slim\n      command: [python, /judge", "command: [python, /judge", "run: image is missing"},
		"no command":           {"command: [python, /grader/grade.py]", "command: []", "grade: command is missing"},
		"bad memory":           {"seconds: 5", "memory: lots", "memory \"lots\""},
		"no memory":            {"seconds: 5", "memory: \"0\"", "memory must be more than 0"},
		"negative time":        {"seconds: 5", "seconds: -1", "seconds must be between"},
		"missing folder":       {"/judge: judge", "/judge: nowhere", "nowhere"},
		"relative target":      {"/judge: judge", "judge: judge", "absolute path"},
		"path with dots":       {"/judge: judge", "/a/../judge: judge", "absolute path"},
		"runner's folder":      {"/judge: judge", "/out/x: judge", "/out/x is used by the runner"},
		"nested folders":       {"/judge: judge", "/solution/judge: judge", "/solution/judge is inside /solution"},
		"unknown task":         {"{task: add,", "{task: sub,", "there is no task \"sub\""},
		"wrong expected value": {"expect: pass", "expect: maybe", "expect must be pass or fail"},
		"reason alone":         {"expect: pass", "expectReason: x", "expectReason needs expect"},
		"bad name":             {"name: valid", "name: Valid Solution", "solution name"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(good, c.old) {
				t.Fatalf("the test is broken: %q is not in the suite", c.old)
			}
			_, err := load(t, strings.Replace(good, c.old, c.new, 1))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want an error with %q", err, c.want)
			}
		})
	}
}

func TestRepeatedNames(t *testing.T) {
	_, err := load(t, good+"  - {task: add, name: valid, dir: valid}\n")
	if err == nil || !strings.Contains(err.Error(), "add/valid is there twice") {
		t.Errorf("got %v", err)
	}
}

func TestAllProblemsAtOnce(t *testing.T) {
	text := strings.Replace(good, "seconds: 5", "memory: lots", 1)
	text = strings.Replace(text, "expect: pass", "expect: maybe", 1)
	_, err := load(t, text)
	if err == nil || !strings.Contains(err.Error(), "lots") || !strings.Contains(err.Error(), "maybe") {
		t.Errorf("got %v", err)
	}
}
