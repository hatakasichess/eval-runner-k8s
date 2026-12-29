// Package runner decides what to start, how much at once, and what to start again.
package runner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/hatakasichess/eval-runner-k8s/internal/kube"
	"github.com/hatakasichess/eval-runner-k8s/internal/payload"
	"github.com/hatakasichess/eval-runner-k8s/internal/results"
	"github.com/hatakasichess/eval-runner-k8s/internal/suite"
)

// Executor runs one try. The real one is kube.Client.
type Executor interface {
	Execute(ctx context.Context, try *kube.Try) (*kube.Result, error)
}

// Runner grades the solutions of a suite.
type Runner struct {
	Executor  Executor
	Namespace string
	RunID     string
	ShimImage string
	Settings  results.Settings
	Backoff   time.Duration // before the first retry; it doubles every time

	// Finished is called after every attempt, never twice at the same time.
	Finished func(results.Attempt)
	// Logs is called after every try. It may be called from several goroutines.
	Logs func(try *kube.Try, result *kube.Result)
}

// Item is one attempt that is ready to start.
type Item struct {
	task        suite.Task
	solution    suite.Solution
	attempt     int
	index       int
	run, grade  []byte
	inputDigest string
}

// Plan reads all files of the suite. Problems with them show up before anything starts.
func Plan(s *suite.Suite, tasks map[string]bool, attempts int) ([]Item, error) {
	grade := map[string][]byte{}
	var items []Item
	for _, solution := range s.Solutions {
		if len(tasks) > 0 && !tasks[solution.Task] {
			continue
		}
		task, _ := s.Task(solution.Task)
		if grade[task.Name] == nil {
			archive, err := pack(s, task.Grade.Files)
			if err != nil {
				return nil, fmt.Errorf("task %s, grade: %w", task.Name, err)
			}
			grade[task.Name] = archive
		}
		files := map[string]string{task.Run.SolutionPath: solution.Dir}
		for target, dir := range task.Run.Files {
			files[target] = dir
		}
		run, err := pack(s, files)
		if err != nil {
			return nil, fmt.Errorf("solution %s/%s: %w", solution.Task, solution.Name, err)
		}
		digest := sha256.New()
		digest.Write(run)
		digest.Write(grade[task.Name])
		for attempt := 1; attempt <= attempts; attempt++ {
			items = append(items, Item{
				task: task, solution: solution, attempt: attempt, index: len(items) + 1,
				run: run, grade: grade[task.Name], inputDigest: hex.EncodeToString(digest.Sum(nil)),
			})
		}
	}
	return items, nil
}

func pack(s *suite.Suite, files map[string]string) ([]byte, error) {
	folders := map[string]string{}
	for target, name := range kube.Folders(kube.Targets(files)) {
		folders[name] = s.Path(files[target])
	}
	return payload.Pack(folders)
}

// Run grades every item and returns the attempts in the order of the plan. After an interruption the ones that
// did not finish are missing: half an attempt says nothing.
func (r *Runner) Run(ctx context.Context, items []Item) []results.Attempt {
	done := make([]*results.Attempt, len(items))
	queue := make(chan int)
	var workers sync.WaitGroup
	var lock sync.Mutex
	for range max(1, r.Settings.Parallel) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range queue {
				if ctx.Err() != nil {
					continue // the interruption came while this one was handed over
				}
				attempt := r.attempt(ctx, items[i])
				if attempt == nil {
					continue
				}
				lock.Lock()
				done[i] = attempt
				if r.Finished != nil {
					r.Finished(*attempt)
				}
				lock.Unlock()
			}
		}()
	}
feed:
	for i := range items {
		select {
		case queue <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(queue)
	workers.Wait()

	var list []results.Attempt
	for _, attempt := range done {
		if attempt != nil {
			list = append(list, *attempt)
		}
	}
	return list
}

// attempt starts tries until one of them says something about the solution. It returns nil after an
// interruption.
func (r *Runner) attempt(ctx context.Context, item Item) *results.Attempt {
	started := time.Now()
	attempt := &results.Attempt{
		Task: item.task.Name, Solution: item.solution.Name, Attempt: item.attempt,
		Expect: item.solution.Expect, ExpectReason: item.solution.ExpectReason, InputSHA256: item.inputDigest,
	}
	backoff := r.Backoff
	for number := 1; ; number++ {
		try := &kube.Try{
			Namespace: r.Namespace, RunID: r.RunID, Index: item.index, Attempt: item.attempt, Number: number,
			Task: item.task, Solution: item.solution.Name, ShimImage: r.ShimImage,
			Nonce: rand.Text(), RunArchive: item.run, GradeArchive: item.grade,
		}
		tryStarted := time.Now()
		result, err := r.Executor.Execute(ctx, try)
		if err != nil {
			return nil
		}
		if r.Logs != nil {
			r.Logs(try, result)
		}
		again := result.Outcome.Retry && number <= r.Settings.Retries
		attempt.Tries = append(attempt.Tries, record(number, result, again, time.Since(tryStarted)))
		if !again {
			finish(attempt, item.solution, result)
			attempt.Seconds = round(time.Since(started))
			return attempt
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff *= 2
	}
}

func finish(attempt *results.Attempt, solution suite.Solution, result *kube.Result) {
	outcome := result.Outcome
	attempt.Verdict, attempt.Reason, attempt.Detail = string(outcome.Verdict), outcome.Reason, outcome.Detail
	if result.Report != nil {
		attempt.Tests = result.Report.Tests
	}
	if solution.Expect != "" {
		same := solution.Expect == attempt.Verdict &&
			(solution.ExpectReason == "" || solution.ExpectReason == attempt.Reason)
		attempt.AsExpected = &same
	}
}

func record(number int, result *kube.Result, retried bool, took time.Duration) results.Try {
	try := results.Try{
		Try: number, Verdict: string(result.Outcome.Verdict), Reason: result.Outcome.Reason,
		Detail: result.Outcome.Detail, Retried: retried, Pod: result.Pod, Node: result.Node, Seconds: round(took),
	}
	for name, step := range result.Steps {
		if try.Steps == nil {
			try.Steps = map[string]results.Step{}
		}
		saved := results.Step{ImageID: step.ImageID, ExitCode: step.ExitCode, Reason: step.Reason}
		if !step.Finished.IsZero() && !step.Started.IsZero() {
			saved.Seconds = round(step.Finished.Sub(step.Started))
		}
		try.Steps[name] = saved
	}
	return try
}

func round(d time.Duration) float64 {
	return float64(d.Round(10*time.Millisecond)) / float64(time.Second)
}
