package kube

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"

	"github.com/hatakasichess/eval-runner-k8s/internal/report"
	"github.com/hatakasichess/eval-runner-k8s/internal/shim"
)

const (
	pollEvery  = 100 * time.Millisecond
	maxLog     = 4 << 20
	apiTimeout = 30 * time.Second
)

// Client starts tries in one namespace.
type Client struct {
	API       kubernetes.Interface
	Namespace string
	Patience  Patience

	pods listers.PodNamespaceLister
}

// Result is what one try gives.
type Result struct {
	Outcome Outcome
	Report  *report.Report
	Pod     string
	Node    string
	Steps   map[string]Step
	Logs    map[string][]byte
}

// Step is what Kubernetes knows about one container. The times have a precision of one second.
type Step struct {
	ImageID  string
	ExitCode int32
	Reason   string
	Started  time.Time
	Finished time.Time
}

// Watch keeps a copy of the pods of a run up to date until the context ends.
func (c *Client) Watch(ctx context.Context, runID string) error {
	factory := informers.NewSharedInformerFactoryWithOptions(c.API, 0,
		informers.WithNamespace(c.Namespace),
		informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.LabelSelector = Selector(runID) }))
	informer := factory.Core().V1().Pods()
	c.pods = informer.Lister().Pods(c.Namespace)
	synced := informer.Informer().HasSynced
	factory.Start(ctx.Done())

	limited, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	if !cache.WaitForCacheSync(limited.Done(), synced) {
		return fmt.Errorf("cannot watch the pods in the namespace %s", c.Namespace)
	}
	return nil
}

// Execute starts one try, waits for its end and removes it. An error means that the context has ended;
// everything else is an outcome.
func (c *Client) Execute(ctx context.Context, try *Try) (*Result, error) {
	defer c.remove(try)
	state := &State{Created: time.Now()}
	if err := c.start(ctx, try); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return &Result{Outcome: *infra("api-error", err.Error())}, nil
	}

	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
		pod, err := c.pod(try, state)
		if err != nil {
			return nil, err
		}
		if pod == nil && state.seen {
			return &Result{Outcome: *infra("pod-deleted", "the pod is gone")}, nil
		}
		outcome, message := Classify(pod, state, c.Patience, time.Now())
		if outcome == nil && message == nil {
			continue
		}
		result := c.collect(ctx, pod)
		if outcome == nil {
			outcome, result.Report = judge(message, result.Logs[StepGrade], try.Nonce)
		}
		result.Outcome = *outcome
		return result, nil
	}
}

func (c *Client) start(ctx context.Context, try *Try) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	job, err := c.API.BatchV1().Jobs(c.Namespace).Create(ctx, try.Job(), metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("cannot create the Job: %w", err)
	}
	owner := metav1.OwnerReference{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID}
	for _, configMap := range try.ConfigMaps(owner) {
		if _, err := c.API.CoreV1().ConfigMaps(c.Namespace).Create(ctx, configMap, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("cannot create the ConfigMap: %w", err)
		}
	}
	_, err = c.API.BatchV1().Jobs(c.Namespace).Patch(ctx, job.Name, types.StrategicMergePatchType,
		[]byte(`{"spec":{"suspend":false}}`), metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("cannot start the Job: %w", err)
	}
	return nil
}

func (c *Client) pod(try *Try, state *State) (*corev1.Pod, error) {
	pods, err := c.pods.List(labels.SelectorFromSet(labels.Set{"batch.kubernetes.io/job-name": try.Name()}))
	if err != nil || len(pods) == 0 {
		return nil, err
	}
	state.seen = true
	return pods[0], nil
}

// collect saves what is known about the pod before it is removed.
func (c *Client) collect(ctx context.Context, pod *corev1.Pod) *Result {
	result := &Result{Steps: map[string]Step{}, Logs: map[string][]byte{}}
	if pod == nil {
		return result
	}
	result.Pod, result.Node = pod.Name, pod.Spec.NodeName
	for _, name := range []string{StepSetup, StepRun, StepGrade} {
		status := container(pod, name)
		step := Step{ImageID: status.ImageID}
		switch {
		case status.State.Terminated != nil:
			end := status.State.Terminated
			step.ExitCode, step.Reason = end.ExitCode, end.Reason
			step.Started, step.Finished = end.StartedAt.Time, end.FinishedAt.Time
		case status.State.Running != nil:
			step.Reason, step.Started = "Running", status.State.Running.StartedAt.Time
		default:
			continue
		}
		result.Steps[name] = step
		log, err := c.log(ctx, pod.Name, name)
		if err != nil {
			log = []byte("the log could not be read: " + err.Error() + "\n")
		}
		result.Logs[name] = log
	}
	return result
}

func (c *Client) log(ctx context.Context, pod, container string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	stream, err := c.API.CoreV1().Pods(c.Namespace).GetLogs(pod, &corev1.PodLogOptions{Container: container}).Stream(ctx)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	return io.ReadAll(io.LimitReader(stream, maxLog))
}

// judge turns the message and the log of the grader into the outcome. A report that is missing or makes no
// sense is a failure of the solution.
func judge(message *shim.GradeResult, log []byte, nonce string) (*Outcome, *report.Report) {
	if message.ReportError != "" {
		return fail("bad-report", message.ReportError), nil
	}
	if message.ReportSHA256 == "" {
		return fail("no-report", "the grader ended normally but wrote no report"), nil
	}
	data, err := findReport(log, message.ReportSHA256)
	if err != nil {
		// The report was there, so it got lost on the way. The solution has no part in that.
		return infra("report-lost", err.Error()), nil
	}
	parsed, err := report.Parse(data, nonce)
	if err != nil {
		return fail("bad-report", report.Clean(err.Error(), 300)), nil
	}
	if *parsed.Passed {
		return &Outcome{Verdict: Pass, Reason: parsed.Reason, Detail: parsed.Detail}, parsed
	}
	return fail(parsed.Reason, parsed.Detail), parsed
}

func findReport(log []byte, checksum string) ([]byte, error) {
	at := bytes.LastIndex(log, []byte(shim.ReportMark))
	if at < 0 {
		return nil, errors.New("the log has no report")
	}
	line, _ := bufio.NewReader(bytes.NewReader(log[at+len(shim.ReportMark):])).ReadString('\n')
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
	if err != nil {
		return nil, errors.New("the report in the log is damaged")
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != checksum {
		return nil, errors.New("the report in the log does not fit its checksum")
	}
	return data, nil
}

// remove deletes the Job. Kubernetes then deletes the pod and the ConfigMaps, which belong to it. The context
// is a new one, because this must also work after an interruption.
func (c *Client) remove(try *Try) {
	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()
	_ = c.API.BatchV1().Jobs(c.Namespace).Delete(ctx, try.Name(), metav1.DeleteOptions{PropagationPolicy: ptr(metav1.DeletePropagationBackground)})
}

// Clean removes everything of a run, or of all runs if the ID is empty, and waits until it is gone. It returns
// the number of Jobs that were still there.
func (c *Client) Clean(ctx context.Context, runID string) (int, error) {
	selected := metav1.ListOptions{LabelSelector: Selector(runID)}
	jobs, err := c.API.BatchV1().Jobs(c.Namespace).List(ctx, selected)
	if err != nil {
		return 0, err
	}
	for _, job := range jobs.Items {
		// One by one and not as a collection: this needs fewer rights.
		err := c.API.BatchV1().Jobs(c.Namespace).Delete(ctx, job.Name, metav1.DeleteOptions{PropagationPolicy: ptr(metav1.DeletePropagationBackground)})
		if err != nil && !apierrors.IsNotFound(err) {
			return 0, err
		}
	}
	for {
		left, err := c.left(ctx, selected)
		if err != nil {
			return 0, err
		}
		if left == 0 {
			return len(jobs.Items), nil
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("%d objects are still there: %w", left, ctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (c *Client) left(ctx context.Context, selected metav1.ListOptions) (int, error) {
	jobs, err := c.API.BatchV1().Jobs(c.Namespace).List(ctx, selected)
	if err != nil {
		return 0, err
	}
	pods, err := c.API.CoreV1().Pods(c.Namespace).List(ctx, selected)
	if err != nil {
		return 0, err
	}
	configMaps, err := c.API.CoreV1().ConfigMaps(c.Namespace).List(ctx, selected)
	if err != nil {
		return 0, err
	}
	return len(jobs.Items) + len(pods.Items) + len(configMaps.Items), nil
}
