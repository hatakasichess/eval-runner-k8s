package kube

import (
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/hatakasichess/eval-runner-k8s/internal/report"
	"github.com/hatakasichess/eval-runner-k8s/internal/shim"
)

// Verdict of an attempt.
type Verdict string

// "error" means that nothing is known about the solution. It never counts as a pass.
const (
	Pass  Verdict = "pass"
	Fail  Verdict = "fail"
	Error Verdict = "error"
)

// Outcome is how a try ended.
type Outcome struct {
	Verdict Verdict
	Reason  string
	Detail  string
	// Retry is set only if the solution cannot have caused the outcome. Otherwise a solution that fails
	// sometimes could ask for another chance.
	Retry bool
}

func fail(reason, detail string) *Outcome { return &Outcome{Fail, reason, detail, false} }
func broken(reason, detail string) *Outcome {
	return &Outcome{Error, reason, detail, false}
}
func infra(reason, detail string) *Outcome { return &Outcome{Error, reason, detail, true} }

// Patience says how long to wait for things that may still get better.
type Patience struct {
	ImagePull time.Duration // since the first failed pull
	Start     time.Duration // from the creation of the Job until the pod is on a node
}

// State is what the runner remembers between two looks at the same pod.
type State struct {
	Created   time.Time // when the Job was started
	pullError time.Time // when the image could first not be pulled
	seen      bool      // the pod exists, or did
}

// Classify looks at a pod. It returns nil, false while there is nothing to say yet. Once the grader has ended
// and left a message, it returns that message; what the report says is up to the caller.
//
// The order matters. What the solution did to itself comes first, so that it stays a failure even if the pod
// is also lost a moment later.
func Classify(pod *corev1.Pod, state *State, patience Patience, now time.Time) (*Outcome, *shim.GradeResult) {
	if pod == nil {
		if now.Sub(state.Created) > patience.Start {
			return infra("no-pod", "the Job has no pod: is the quota of the namespace used up?"), nil
		}
		return nil, nil
	}
	setup, run, grade := container(pod, StepSetup), container(pod, StepRun), container(pod, StepGrade)

	if end := run.State.Terminated; end != nil {
		switch {
		case end.Reason == "OOMKilled":
			return fail("memory-limit", "the solution used more memory than allowed"), nil
		case end.ExitCode == shim.ExitTimeLimit:
			return fail("time-limit", "the solution was stopped after its time"), nil
		case end.ExitCode == shim.ExitOutputLimit:
			return fail("output-limit", "the solution printed more than allowed"), nil
		}
	}

	if outcome := lost(pod); outcome != nil {
		return outcome, nil
	}

	if end := setup.State.Terminated; end != nil && end.ExitCode != 0 {
		if end.ExitCode == shim.ExitNetworkOpen {
			return infra("network-open", "the pod could reach the network, so the solution was not started"), nil
		}
		return infra("setup-failed", describe(end)), nil
	}

	if end := run.State.Terminated; end != nil && end.ExitCode != 0 {
		switch {
		case notStarted(end):
			return infra("container-not-started", describe(end)), nil
		case end.ExitCode == shim.ExitNotStarted:
			return broken("command-not-started", "the command of the task cannot be started, see the log"), nil
		case pod.Status.Reason == "DeadlineExceeded":
			return fail("time-limit", "the pod was stopped while the solution was running"), nil
		}
		// The shim is process 1 and passes no exit code on. If it is gone, the solution did it.
		return fail("run-killed", describe(end)), nil
	}

	if end := grade.State.Terminated; end != nil {
		return graded(pod, end)
	}

	if pod.Status.Phase == corev1.PodFailed {
		return failedPod(pod, run)
	}
	return waiting(pod, state, patience, now), nil
}

// lost finds the cases in which somebody else ended the pod.
func lost(pod *corev1.Pod) *Outcome {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.DisruptionTarget && condition.Status == corev1.ConditionTrue {
			return infra("pod-disrupted", condition.Reason+": "+condition.Message)
		}
	}
	if pod.DeletionTimestamp != nil {
		return infra("pod-deleted", "the pod was deleted from outside")
	}
	if pod.Status.Phase == corev1.PodUnknown || pod.Status.Reason == "NodeLost" {
		return infra("node-lost", pod.Status.Message)
	}
	return nil
}

func graded(pod *corev1.Pod, end *corev1.ContainerStateTerminated) (*Outcome, *shim.GradeResult) {
	switch {
	case notStarted(end):
		return infra("container-not-started", describe(end)), nil
	case end.Reason == "OOMKilled":
		return broken("grader-memory-limit", "the grader used more memory than allowed"), nil
	case pod.Status.Reason == "DeadlineExceeded":
		return broken("grader-time-limit", "the pod was stopped while the grader was running"), nil
	case end.ExitCode != 0:
		return broken("grader-crashed", describe(end)), nil
	}
	var message shim.GradeResult
	if err := json.Unmarshal([]byte(end.Message), &message); err != nil {
		return broken("grader-crashed", "the container left no message"), nil
	}
	switch {
	case message.StartError != "":
		return broken("grader-crashed", "the command cannot be started: "+message.StartError), nil
	case message.TimedOut:
		return broken("grader-time-limit", "the grader was stopped after its time"), nil
	case message.Flooded:
		return broken("grader-crashed", "the grader printed too much"), nil
	case message.ExitCode != 0:
		// A report next to a crash is not used: nobody knows how far the grader got.
		return broken("grader-crashed", fmt.Sprintf("the grader ended with exit code %d", message.ExitCode)), nil
	}
	return nil, &message
}

// failedPod handles pods that Kubernetes ended without a clear state of the containers.
func failedPod(pod *corev1.Pod, run corev1.ContainerStatus) (*Outcome, *shim.GradeResult) {
	started := run.State.Running != nil || run.State.Terminated != nil
	detail := pod.Status.Reason + ": " + pod.Status.Message
	switch {
	case !started:
		return infra("pod-failed", detail), nil
	case pod.Status.Reason == "DeadlineExceeded" && run.State.Terminated != nil:
		return broken("grader-time-limit", "the pod was stopped while the grader was running"), nil
	case pod.Status.Reason == "DeadlineExceeded":
		return fail("time-limit", "the pod was stopped while the solution was running"), nil
	case pod.Status.Reason == "Evicted":
		// Kubernetes marks an eviction that is due to the node, see lost. This one is due to the pod.
		return fail("disk-limit", detail), nil
	}
	return broken("pod-failed", detail), nil
}

// waiting looks for reasons why the pod will never start.
func waiting(pod *corev1.Pod, state *State, patience Patience, now time.Time) *Outcome {
	statuses := append(append([]corev1.ContainerStatus(nil), pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...)
	pulling := false
	for _, status := range statuses {
		if status.State.Waiting == nil {
			continue
		}
		detail := status.Name + ": " + status.State.Waiting.Message
		switch status.State.Waiting.Reason {
		case "InvalidImageName", "ErrImageNeverPull":
			return broken("image-invalid", detail)
		case "ErrImagePull", "ImagePullBackOff":
			pulling = true
			if state.pullError.IsZero() {
				state.pullError = now
			}
			if now.Sub(state.pullError) >= patience.ImagePull {
				return infra("image-not-pulled", detail)
			}
		case "CreateContainerConfigError", "CreateContainerError", "RunContainerError":
			return infra("container-not-started", detail)
		}
	}
	if !pulling && pod.Spec.NodeName == "" && now.Sub(state.Created) > patience.Start {
		return infra("not-scheduled", unschedulable(pod))
	}
	return nil
}

func unschedulable(pod *corev1.Pod) string {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled {
			return condition.Message
		}
	}
	return "the pod got no node"
}

// notStarted tells whether the container failed before its first process ran.
func notStarted(end *corev1.ContainerStateTerminated) bool {
	return end.Reason == "StartError" || end.Reason == "ContainerCannotRun" || end.Reason == "ContainerStatusUnknown"
}

// describe leaves the message out for the solution's step: the solution can write it.
func describe(end *corev1.ContainerStateTerminated) string {
	text := fmt.Sprintf("%s, exit code %d", end.Reason, end.ExitCode)
	if notStarted(end) {
		text += ": " + report.Clean(end.Message, 300)
	}
	return text
}

func container(pod *corev1.Pod, name string) corev1.ContainerStatus {
	for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, status := range list {
			if status.Name == name {
				return status
			}
		}
	}
	return corev1.ContainerStatus{}
}
