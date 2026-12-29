package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func call(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := command(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestCommandLine(t *testing.T) {
	const suite = "../../e2e/testdata/verdicts.yaml"
	for name, c := range map[string]struct {
		args []string
		code int
		want string
	}{
		"nothing":           {nil, exitProblem, "usage:"},
		"unknown command":   {[]string{"start"}, exitProblem, "usage:"},
		"version":           {[]string{"version"}, exitOK, "dev"},
		"help":              {[]string{"run", "-h"}, exitOK, "-parallel"},
		"no suite":          {[]string{"run"}, exitProblem, "usage: eval-runner run <suite.yaml>"},
		"two suites":        {[]string{"run", "a", "b"}, exitProblem, "usage: eval-runner run <suite.yaml>"},
		"suite is missing":  {[]string{"check", "no-such-file.yaml"}, exitProblem, "no-such-file.yaml"},
		"check":             {[]string{"check", suite}, exitOK, "verdicts: 2 tasks, 16 solutions"},
		"unknown task":      {[]string{"run", suite, "--task", "sum,sub"}, exitProblem, `there is no task "sub"`},
		"no parallelism":    {[]string{"run", suite, "--parallel", "0"}, exitProblem, "must be at least 1"},
		"unknown option":    {[]string{"run", suite, "--paralel", "2"}, exitProblem, "paralel"},
		"clean has no file": {[]string{"clean", "x"}, exitProblem, "usage: eval-runner clean"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := call(c.args...)
			if code != c.code || !strings.Contains(stdout+stderr, c.want) {
				t.Errorf("exit code %d, %s%s", code, stdout, stderr)
			}
		})
	}
}

func TestTableOfAnEarlierRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "results.json")
	text := `{"schema":1,"planned":1,"attempts":[{"task":"a","solution":"b","verdict":"pass","reason":"ok"}],"summary":{"pass":1}}`
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, stdout, _ := call("table", path); code != exitOK || !strings.Contains(stdout, "| a | b | pass | ok | - |") {
		t.Errorf("exit code %d, %s", code, stdout)
	}
}
