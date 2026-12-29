package kube

import (
	"context"
	"errors"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func newClient(t *testing.T) (*Client, *fake.Clientset) {
	t.Helper()
	api := fake.NewClientset()
	c := &Client{API: api, Namespace: "evals", Patience: Patience{Start: 300 * time.Millisecond}}
	if err := c.Watch(t.Context(), "x"); err != nil {
		t.Fatal(err)
	}
	return c, api
}

func jobs(t *testing.T, api *fake.Clientset) int {
	t.Helper()
	list, err := api.BatchV1().Jobs("evals").List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return len(list.Items)
}

// The first pod may only start when its files are there: the Job waits, then the files come, then it starts.
func TestStartOrder(t *testing.T) {
	c, api := newClient(t)
	if err := c.start(t.Context(), exampleTry()); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, action := range api.Actions() {
		if verb := action.GetVerb(); verb == "create" || verb == "patch" {
			order = append(order, verb+" "+action.GetResource().Resource)
		}
	}
	want := []string{"create jobs", "create configmaps", "create configmaps", "create configmaps", "patch jobs"}
	if len(order) != len(want) {
		t.Fatalf("%v", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Errorf("%v, want %v", order, want)
		}
	}
	job, err := api.BatchV1().Jobs("evals").Get(t.Context(), exampleTry().Name(), metav1.GetOptions{})
	if err != nil || *job.Spec.Suspend {
		t.Errorf("the Job has not started: %v", err)
	}
}

func TestProblemsOfTheAPIAreRetried(t *testing.T) {
	c, api := newClient(t)
	api.PrependReactor("create", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("the server is busy")
	})
	result, err := c.Execute(t.Context(), exampleTry())
	if err != nil || result.Outcome.Reason != "api-error" || !result.Outcome.Retry {
		t.Errorf("%+v, %v", result, err)
	}
	if n := jobs(t, api); n != 0 {
		t.Errorf("%d Jobs are left", n)
	}
}

func TestJobWithoutAPod(t *testing.T) {
	c, api := newClient(t)
	result, err := c.Execute(t.Context(), exampleTry())
	if err != nil || result.Outcome.Reason != "no-pod" || !result.Outcome.Retry {
		t.Errorf("%+v, %v", result, err)
	}
	if n := jobs(t, api); n != 0 {
		t.Errorf("%d Jobs are left", n)
	}
}

func TestInterruptedTryIsRemoved(t *testing.T) {
	c, api := newClient(t)
	c.Patience.Start = time.Hour
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if result, err := c.Execute(ctx, exampleTry()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%+v, %v", result, err)
	}
	if n := jobs(t, api); n != 0 {
		t.Errorf("%d Jobs are left", n)
	}
}
