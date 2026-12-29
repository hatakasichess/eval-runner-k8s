//go:build e2e

package e2e

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/hatakasichess/eval-runner-k8s/internal/kube"
)

// running tells whether the solution's container of a pod has started.
func running(pod corev1.Pod) bool {
	for _, status := range pod.Status.InitContainerStatuses {
		if status.Name == kube.StepRun && status.State.Running != nil {
			return true
		}
	}
	return false
}

func TestLostPodIsReplaced(t *testing.T) {
	t.Parallel()
	api := admin(t)
	s := start(t, slowSuite(t, 6))
	var name string
	eventually(t, "the solution is not running", time.Minute, func() bool {
		for _, pod := range pods(t, api, slowSelector(t)) {
			if running(pod) {
				name = pod.Name
			}
		}
		return name != ""
	})
	if err := api.CoreV1().Pods(namespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	a := s.wait(0).Attempts[0]
	if a.Verdict != "pass" || len(a.Tries) != 2 || a.Tries[0].Reason != "pod-deleted" || !a.Tries[0].Retried {
		t.Errorf("%+v", a)
	}
}

func TestParallelLimit(t *testing.T) {
	t.Parallel()
	api := admin(t)
	s := start(t, slowSuite(t, 2), "--attempts", "5", "--parallel", "2")
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = s.cmd.Process.Signal(syscall.Signal(0))
		for s.cmd.Process.Signal(syscall.Signal(0)) == nil && s.cmd.ProcessState == nil {
			time.Sleep(50 * time.Millisecond)
		}
	}()
	most := make(chan int)
	go func() {
		highest := 0
		for {
			active := 0
			for _, pod := range pods(t, api, slowSelector(t)) {
				if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed && pod.DeletionTimestamp == nil {
					active++
				}
			}
			highest = max(highest, active)
			select {
			case <-ended:
				most <- highest
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	file := s.wait(0)
	if got := <-most; got != 2 {
		t.Errorf("%d pods at the same time, want 2", got)
	}
	if file.Summary.Pass != 5 {
		t.Errorf("%+v", file.Summary)
	}
}

var runIDRule = regexp.MustCompile(`\d{6}-\d{6}-[a-z0-9]{4}`)

// runID finds the ID of the run through its pods and waits until a solution is running.
func waitForRun(t *testing.T) string {
	t.Helper()
	api, id := admin(t), ""
	eventually(t, "the solution is not running", time.Minute, func() bool {
		for _, pod := range pods(t, api, slowSelector(t)) {
			if running(pod) {
				id = pod.Labels[kube.LabelRun]
			}
		}
		return id != ""
	})
	if !runIDRule.MatchString(id) {
		t.Fatalf("run ID %q", id)
	}
	return id
}

func TestInterruptedRunCleansUp(t *testing.T) {
	t.Parallel()
	s := start(t, slowSuite(t, 60), "--attempts", "4", "--parallel", "2")
	id := waitForRun(t)
	if err := s.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	file := s.wait(130)
	if !file.Interrupted || len(file.Attempts) != 0 || file.Planned != 4 {
		t.Errorf("interrupted %v, %d of %d attempts", file.Interrupted, len(file.Attempts), file.Planned)
	}
	if n := left(t, admin(t), id); n != 0 {
		t.Errorf("%d objects are left", n)
	}
}

func TestCleanAfterAKilledRun(t *testing.T) {
	t.Parallel()
	s := start(t, slowSuite(t, 60))
	id := waitForRun(t)
	if err := s.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = s.cmd.Wait()
	if n := left(t, admin(t), id); n == 0 {
		t.Fatal("nothing is left, so the test shows nothing")
	}
	out, err := exec.Command(binary, "clean", "--run", id, "--as", runnerUser).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "removed 1 Jobs") {
		t.Errorf("%s, %v", out, err)
	}
	if n := left(t, admin(t), id); n != 0 {
		t.Errorf("%d objects are left", n)
	}
}
