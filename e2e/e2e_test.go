//go:build e2e

// Package e2e runs the real program against a real cluster. "make up load" prepares the cluster.
package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/hatakasichess/eval-runner-k8s/internal/kube"
	"github.com/hatakasichess/eval-runner-k8s/internal/results"
)

const (
	namespace  = "evals"
	runnerUser = "system:serviceaccount:evals:eval-runner"
	python     = "python:3.13-slim@sha256:168d3a5d10f2152f8e8d77b6843ac82c22a846cfefeef7afdf9aa630404e82a7"
)

var binary string

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "eval-runner-e2e-")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		binary = filepath.Join(dir, "eval-runner")
		build := exec.Command("go", "build", "-o", binary, "../cmd/eval-runner")
		if out, err := build.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "%s\n%v\n", out, err)
			return 1
		}
		return m.Run()
	}())
}

func config(t *testing.T) *rest.Config {
	t.Helper()
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, nil).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	return config
}

// admin may do everything. The program under test never gets these rights.
func admin(t *testing.T) *kubernetes.Clientset {
	t.Helper()
	return kubernetes.NewForConfigOrDie(config(t))
}

type session struct {
	t      *testing.T
	cmd    *exec.Cmd
	out    string
	stdout bytes.Buffer
	stderr bytes.Buffer
}

// start calls "eval-runner run" as the user that Terraform made for it.
func start(t *testing.T, suite string, options ...string) *session {
	t.Helper()
	s := &session{t: t, out: t.TempDir()}
	s.cmd = runnerCommand(s, suite, append([]string{"--as", runnerUser}, options...)...)
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return s
}

func runnerCommand(s *session, suite string, options ...string) *exec.Cmd {
	cmd := exec.Command(binary, append([]string{"run", suite, "--out", s.out}, options...)...)
	cmd.Stdout, cmd.Stderr = &s.stdout, &s.stderr
	return cmd
}

func (s *session) wait(code int) *results.File {
	s.t.Helper()
	err := s.cmd.Wait()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		s.t.Fatal(err)
	}
	if got := s.cmd.ProcessState.ExitCode(); got != code {
		s.t.Fatalf("exit code %d, want %d\n%s\n%s", got, code, s.stderr.String(), s.stdout.String())
	}
	file, err := results.Load(filepath.Join(s.out, "results.json"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Log("\n" + s.stdout.String())
	return file
}

func (s *session) log(name string) string {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.out, "logs", name))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}

func eventually(t *testing.T, what string, limit time.Duration, done func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); !done(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited %s: %s", limit, what)
		}
	}
}

func pods(t *testing.T, api kubernetes.Interface, selector string) []corev1.Pod {
	t.Helper()
	list, err := api.CoreV1().Pods(namespace).List(context.Background(), metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func left(t *testing.T, api kubernetes.Interface, runID string) int {
	t.Helper()
	options := metav1.ListOptions{LabelSelector: kube.Selector(runID)}
	jobs, err := api.BatchV1().Jobs(namespace).List(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	configMaps, err := api.CoreV1().ConfigMaps(namespace).List(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	return len(jobs.Items) + len(configMaps.Items) + len(pods(t, api, kube.Selector(runID)))
}

// slowSuite has one valid solution that takes some seconds.
func slowSuite(t *testing.T, seconds int) string {
	t.Helper()
	dir := t.TempDir()
	grader, err := filepath.Abs("testdata/grader")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "solution", "main.py"), fmt.Sprintf("import time\ntime.sleep(%d)\nprint(5)\n", seconds))
	write(t, filepath.Join(dir, "suite.yaml"), fmt.Sprintf(`
name: slow
tasks:
  - name: slow-%[4]s
    run: {image: "%[1]s", command: [python, -I, /solution/main.py], cpu: 250m, memory: 64Mi, seconds: %[2]d}
    grade: {image: "%[1]s", command: [python, /grader/grade.py], files: {/grader: "%[3]s"}, cpu: 250m, memory: 64Mi}
solutions:
  - {task: slow-%[4]s, name: valid, dir: solution, expect: pass}
`, python, seconds+30, grader, strings.ToLower(regexp.MustCompile("[^A-Za-z]").ReplaceAllString(t.Name(), ""))))
	return filepath.Join(dir, "suite.yaml")
}

func slowSelector(t *testing.T) string {
	return kube.LabelTask + "=slow-" + strings.ToLower(regexp.MustCompile("[^A-Za-z]").ReplaceAllString(t.Name(), ""))
}

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
