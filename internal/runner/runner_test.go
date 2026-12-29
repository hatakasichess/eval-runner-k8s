package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hatakasichess/eval-runner-k8s/internal/kube"
	"github.com/hatakasichess/eval-runner-k8s/internal/results"
	"github.com/hatakasichess/eval-runner-k8s/internal/suite"
)

type fake func(ctx context.Context, try *kube.Try) (*kube.Result, error)

func (f fake) Execute(ctx context.Context, try *kube.Try) (*kube.Result, error) { return f(ctx, try) }

func result(verdict kube.Verdict, reason string, retry bool) *kube.Result {
	return &kube.Result{Outcome: kube.Outcome{Verdict: verdict, Reason: reason, Retry: retry}}
}

func items(count int, expect, reason string) []Item {
	var list []Item
	for i := range count {
		list = append(list, Item{index: i + 1, attempt: 1, task: suite.Task{Name: "t"}, solution: suite.Solution{Name: "s", Expect: expect, ExpectReason: reason}})
	}
	return list
}

func TestRetriesOnlyTheInfrastructure(t *testing.T) {
	lost, wrong, passed := result(kube.Error, "pod-deleted", true), result(kube.Fail, "wrong-answer", false), result(kube.Pass, "ok", false)
	crashed := result(kube.Error, "grader-crashed", false)
	for name, c := range map[string]struct {
		answers []*kube.Result
		tries   int
		verdict string
	}{
		"a failure stays":           {[]*kube.Result{wrong, passed}, 1, "fail"},
		"a crashed grader stays":    {[]*kube.Result{crashed, passed}, 1, "error"},
		"a lost pod is replaced":    {[]*kube.Result{lost, passed}, 2, "pass"},
		"a failure after a problem": {[]*kube.Result{lost, wrong, passed}, 2, "fail"},
		"not forever":               {[]*kube.Result{lost, lost, lost, passed}, 3, "error"},
	} {
		t.Run(name, func(t *testing.T) {
			nonces := map[string]bool{}
			r := Runner{Settings: results.Settings{Parallel: 1, Retries: 2}, Executor: fake(func(_ context.Context, try *kube.Try) (*kube.Result, error) {
				nonces[try.Nonce] = true
				return c.answers[try.Number-1], nil
			})}
			got := r.Run(context.Background(), items(1, "", ""))
			if len(got) != 1 || got[0].Verdict != c.verdict || len(got[0].Tries) != c.tries {
				t.Fatalf("%+v", got)
			}
			if len(nonces) != c.tries {
				t.Error("two tries had the same nonce")
			}
		})
	}
}

func TestParallelLimit(t *testing.T) {
	var now, most atomic.Int32
	r := Runner{Settings: results.Settings{Parallel: 3}, Executor: fake(func(context.Context, *kube.Try) (*kube.Result, error) {
		n := now.Add(1)
		for old := most.Load(); n > old && !most.CompareAndSwap(old, n); old = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		return result(kube.Pass, "ok", false), nil
	})}
	if got := r.Run(context.Background(), items(12, "", "")); len(got) != 12 || most.Load() != 3 {
		t.Errorf("%d attempts, at most %d at the same time", len(got), most.Load())
	}
}

func TestInterruption(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var started atomic.Int32
	r := Runner{Settings: results.Settings{Parallel: 2}, Executor: fake(func(ctx context.Context, try *kube.Try) (*kube.Result, error) {
		started.Add(1)
		if try.Index == 1 {
			return result(kube.Pass, "ok", false), nil
		}
		if started.Load() >= 3 {
			cancel()
		}
		<-ctx.Done()
		return nil, ctx.Err()
	})}
	got := r.Run(ctx, items(10, "", ""))
	if len(got) != 1 || got[0].Verdict != "pass" {
		t.Errorf("only the finished attempt should be there: %+v", got)
	}
	if started.Load() > 3 {
		t.Errorf("%d attempts were started", started.Load())
	}
}

func TestExpectations(t *testing.T) {
	for _, c := range []struct {
		expect, reason string
		want           string
	}{{"", "", "nothing"}, {"fail", "", "yes"}, {"fail", "wrong-answer", "yes"}, {"fail", "time-limit", "no"}, {"pass", "", "no"}} {
		r := Runner{Executor: fake(func(context.Context, *kube.Try) (*kube.Result, error) {
			return result(kube.Fail, "wrong-answer", false), nil
		})}
		got := "nothing"
		if same := r.Run(context.Background(), items(1, c.expect, c.reason))[0].AsExpected; same != nil {
			got = map[bool]string{true: "yes", false: "no"}[*same]
		}
		if got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestOrderAndCallback(t *testing.T) {
	var lock sync.Mutex
	seen := 0
	r := Runner{
		Settings: results.Settings{Parallel: 4},
		Finished: func(results.Attempt) { lock.Lock(); seen++; lock.Unlock() },
		Executor: fake(func(_ context.Context, try *kube.Try) (*kube.Result, error) {
			time.Sleep(time.Duration(10-try.Index) * 5 * time.Millisecond)
			return result(kube.Pass, string(rune('a'+try.Index)), false), nil
		}),
	}
	got := r.Run(context.Background(), items(8, "", ""))
	for i, attempt := range got {
		if attempt.Reason != string(rune('b'+i)) {
			t.Errorf("attempt %d is not at its place", i)
		}
	}
	if seen != 8 {
		t.Errorf("the callback saw %d", seen)
	}
}

func TestPlan(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"judge/j": "1", "good/a": "1", "bad/a": "2",
		"suite.yaml": `
name: s
tasks:
  - {name: one, run: {image: i, command: [c], files: {/judge: judge}}, grade: {image: i, command: [c], files: {/judge: judge}}}
  - {name: two, run: {image: i, command: [c]}, grade: {image: i, command: [c]}}
solutions:
  - {task: one, name: good, dir: good}
  - {task: one, name: bad, dir: bad}
  - {task: two, name: good, dir: good}
`,
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := suite.Load(filepath.Join(dir, "suite.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Plan(s, nil, 2)
	if err != nil || len(plan) != 6 {
		t.Fatalf("%d items, %v", len(plan), err)
	}
	if plan[0].inputDigest != plan[1].inputDigest || plan[0].inputDigest == plan[2].inputDigest {
		t.Error("the digest must be the same for the same files only")
	}
	if plan, _ = Plan(s, map[string]bool{"two": true}, 1); len(plan) != 1 || plan[0].task.Name != "two" {
		t.Errorf("%+v", plan)
	}
	if err := os.Remove(filepath.Join(dir, "bad", "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "bad")); err != nil {
		t.Fatal(err)
	}
	if _, err = Plan(s, nil, 1); err == nil || !strings.Contains(err.Error(), "one/bad") {
		t.Errorf("got %v", err)
	}
}
