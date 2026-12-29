// Package kube turns one try of one attempt into a Kubernetes Job, and what happened to it into an outcome.
package kube

import "fmt"

// Labels on everything that the runner creates. Clean-up finds things by them.
const (
	LabelManaged  = "app.kubernetes.io/managed-by"
	LabelRun      = "eval-runner/run"
	LabelTask     = "eval-runner/task"
	LabelSolution = "eval-runner/solution"
	LabelAttempt  = "eval-runner/attempt"
	LabelTry      = "eval-runner/try"

	ManagedBy = "eval-runner"
)

// Containers of the pod, in the order in which they run.
const (
	StepSetup = "setup"
	StepRun   = "run"
	StepGrade = "grade"
)

// Selector finds everything of one run, or of all runs if the ID is empty.
func Selector(runID string) string {
	selector := LabelManaged + "=" + ManagedBy
	if runID != "" {
		selector += "," + LabelRun + "=" + runID
	}
	return selector
}

func jobName(runID string, index, try int) string {
	return fmt.Sprintf("eval-%s-%d-t%d", runID, index, try)
}
