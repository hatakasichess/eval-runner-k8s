package kube

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	now      = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	patience = Patience{ImagePull: 30 * time.Second, Start: time.Minute}
)

func ended(code int32, reason, message string) corev1.ContainerState {
	return corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, Reason: reason, Message: message}}
}

func waits(reason string) corev1.ContainerState {
	return corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}
}

var (
	completed = ended(0, "Completed", "")
	running   = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	idle      = waits("PodInitializing")
)

func pod(setup, run, grade corev1.ContainerState, change ...func(*corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{Spec: corev1.PodSpec{NodeName: "node"}, Status: corev1.PodStatus{
		Phase:                 corev1.PodRunning,
		InitContainerStatuses: []corev1.ContainerStatus{{Name: StepSetup, State: setup}, {Name: StepRun, State: run}},
		ContainerStatuses:     []corev1.ContainerStatus{{Name: StepGrade, State: grade}},
	}}
	for _, f := range change {
		f(p)
	}
	return p
}

func failed(reason string) func(*corev1.Pod) {
	return func(p *corev1.Pod) { p.Status.Phase, p.Status.Reason = corev1.PodFailed, reason }
}

func deleted(p *corev1.Pod) { p.DeletionTimestamp = &metav1.Time{Time: now} }

func disrupted(p *corev1.Pod) {
	p.Status.Conditions = append(p.Status.Conditions, corev1.PodCondition{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, Reason: "TerminationByKubelet"})
}

func noNode(p *corev1.Pod) { p.Spec.NodeName = "" }

func TestClassify(t *testing.T) {
	const (
		again = true
		never = false
	)
	for name, c := range map[string]struct {
		pod     *corev1.Pod
		verdict Verdict
		reason  string
		retry   bool
	}{
		// The solution did it: a failure, and never a second chance.
		"memory":                       {pod(completed, ended(137, "OOMKilled", ""), idle, failed("")), Fail, "memory-limit", never},
		"time":                         {pod(completed, ended(124, "Error", ""), idle, failed("")), Fail, "time-limit", never},
		"output":                       {pod(completed, ended(125, "Error", ""), idle, failed("")), Fail, "output-limit", never},
		"shim was stopped":             {pod(completed, ended(143, "Error", ""), idle, failed("")), Fail, "run-killed", never},
		"deadline, run still running":  {pod(completed, running, idle, failed("DeadlineExceeded")), Fail, "time-limit", never},
		"deadline, run just stopped":   {pod(completed, ended(143, "Error", ""), idle, failed("DeadlineExceeded")), Fail, "time-limit", never},
		"evicted because of its disk":  {pod(completed, running, idle, failed("Evicted")), Fail, "disk-limit", never},
		"memory, then the pod is lost": {pod(completed, ended(137, "OOMKilled", ""), idle, disrupted, deleted), Fail, "memory-limit", never},
		"time, then the pod is lost":   {pod(completed, ended(124, "Error", ""), idle, deleted), Fail, "time-limit", never},

		// The task is broken: not a failure of the solution. But it could have caused it, so no retry.
		"command does not start":         {pod(completed, ended(126, "Error", ""), idle, failed("")), Error, "command-not-started", never},
		"grader without memory":          {pod(completed, completed, ended(137, "OOMKilled", ""), failed("")), Error, "grader-memory-limit", never},
		"grader's container died":        {pod(completed, completed, ended(1, "Error", ""), failed("")), Error, "grader-crashed", never},
		"grader left no message":         {pod(completed, completed, completed), Error, "grader-crashed", never},
		"grader left nonsense":           {pod(completed, completed, ended(0, "Completed", "PASSED")), Error, "grader-crashed", never},
		"grader's exit code":             {pod(completed, completed, ended(0, "Completed", `{"exitCode":1,"reportSha256":"ab"}`)), Error, "grader-crashed", never},
		"grader does not start":          {pod(completed, completed, ended(0, "Completed", `{"exitCode":126,"startError":"x"}`)), Error, "grader-crashed", never},
		"grader's time":                  {pod(completed, completed, ended(0, "Completed", `{"exitCode":137,"timedOut":true}`)), Error, "grader-time-limit", never},
		"grader printed too much":        {pod(completed, completed, ended(0, "Completed", `{"exitCode":137,"flooded":true}`)), Error, "grader-crashed", never},
		"deadline while grading":         {pod(completed, completed, ended(143, "Error", ""), failed("DeadlineExceeded")), Error, "grader-time-limit", never},
		"deadline, grader still running": {pod(completed, completed, running, failed("DeadlineExceeded")), Error, "grader-time-limit", never},
		"wrong image name":               {pod(waits("InvalidImageName"), idle, idle), Error, "image-invalid", never},

		// Somebody else did it: another try.
		"network is open":              {pod(ended(10, "Error", ""), idle, idle, failed("")), Error, "network-open", again},
		"setup failed":                 {pod(ended(11, "Error", ""), idle, idle, failed("")), Error, "setup-failed", again},
		"deleted while running":        {pod(completed, ended(143, "Error", ""), idle, deleted), Error, "pod-deleted", again},
		"deleted while grading":        {pod(completed, completed, ended(143, "Error", ""), deleted), Error, "pod-deleted", again},
		"evicted because of the node":  {pod(completed, running, idle, failed("Evicted"), disrupted), Error, "pod-disrupted", again},
		"container runtime failed":     {pod(completed, ended(128, "StartError", "x"), idle, failed("")), Error, "container-not-started", again},
		"grader's runtime failed":      {pod(completed, completed, ended(128, "StartError", "x"), failed("")), Error, "container-not-started", again},
		"container cannot be made":     {pod(completed, waits("CreateContainerError"), idle), Error, "container-not-started", again},
		"deadline before the solution": {pod(running, idle, idle, failed("DeadlineExceeded")), Error, "pod-failed", again},
		"refused by the node":          {pod(idle, idle, idle, failed("OutOfcpu")), Error, "pod-failed", again},
	} {
		t.Run(name, func(t *testing.T) {
			outcome, message := Classify(c.pod, &State{Created: now}, patience, now)
			if message != nil || outcome == nil {
				t.Fatalf("no outcome: %+v", message)
			}
			if outcome.Verdict != c.verdict || outcome.Reason != c.reason || outcome.Retry != c.retry {
				t.Errorf("got %+v", *outcome)
			}
		})
	}
}

func TestClassifyWaits(t *testing.T) {
	for name, p := range map[string]*corev1.Pod{
		"no pod yet":       nil,
		"no node yet":      pod(idle, idle, idle, noNode),
		"setup is running": pod(running, idle, idle),
		"run is running":   pod(completed, running, idle),
		"run has ended":    pod(completed, completed, idle),
		"grade is running": pod(completed, completed, running),
	} {
		if outcome, message := Classify(p, &State{Created: now}, patience, now.Add(time.Second)); outcome != nil || message != nil {
			t.Errorf("%s: %+v, %+v", name, outcome, message)
		}
	}
	// The time to wait for a node must not end a pod that is running.
	if outcome, _ := Classify(pod(completed, running, idle), &State{Created: now}, patience, now.Add(time.Hour)); outcome != nil {
		t.Errorf("%+v", outcome)
	}
}

func TestClassifyLosesPatience(t *testing.T) {
	for name, c := range map[string]struct {
		pod    *corev1.Pod
		reason string
	}{
		"no pod":  {nil, "no-pod"},
		"no node": {pod(idle, idle, idle, noNode), "not-scheduled"},
	} {
		outcome, _ := Classify(c.pod, &State{Created: now}, patience, now.Add(patience.Start+time.Second))
		if outcome == nil || outcome.Reason != c.reason || !outcome.Retry {
			t.Errorf("%s: %+v", name, outcome)
		}
	}

	// The time for the image starts with the first error, also when the reason goes back and forth.
	state := &State{Created: now}
	for _, step := range []struct {
		after  time.Duration
		reason string
		ends   bool
	}{{50 * time.Second, "ErrImagePull", false}, {60 * time.Second, "ImagePullBackOff", false}, {70 * time.Second, "ErrImagePull", false}, {80 * time.Second, "ImagePullBackOff", true}} {
		outcome, _ := Classify(pod(completed, waits(step.reason), idle), state, patience, now.Add(step.after))
		if (outcome != nil) != step.ends {
			t.Errorf("after %s: %+v", step.after, outcome)
		}
	}
}

func TestClassifyGivesTheMessage(t *testing.T) {
	outcome, message := Classify(pod(completed, completed, ended(0, "Completed", `{"exitCode":0,"reportSha256":"ab"}`)), &State{Created: now}, patience, now)
	if outcome != nil || message == nil || message.ReportSHA256 != "ab" {
		t.Errorf("%+v, %+v", outcome, message)
	}
}

// The solution can write the termination message of its own container.
func TestClassifyIgnoresTheMessageOfTheSolution(t *testing.T) {
	outcome, _ := Classify(pod(completed, ended(1, "Error", `{"exitCode":0,"reportSha256":"ab"}`), idle, failed("")), &State{Created: now}, patience, now)
	if outcome == nil || outcome.Verdict != Fail || outcome.Detail != "Error, exit code 1" {
		t.Errorf("%+v", outcome)
	}
}
