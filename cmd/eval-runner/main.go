// eval-runner grades solutions of coding agents, each attempt in a Kubernetes Job of its own.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/hatakasichess/eval-runner-k8s/internal/kube"
	"github.com/hatakasichess/eval-runner-k8s/internal/results"
	"github.com/hatakasichess/eval-runner-k8s/internal/runner"
	"github.com/hatakasichess/eval-runner-k8s/internal/suite"
)

// version is set by the Makefile.
var version = "dev"

const (
	exitOK          = 0
	exitUnexpected  = 1 // a verdict differs from the known one
	exitProblem     = 2 // an attempt has no verdict, or the program itself failed
	exitInterrupted = 130
)

const usage = `usage: eval-runner <command> [options]

  run <suite.yaml>     grade the solutions of a suite
  check <suite.yaml>   read a suite and its files, start nothing
  table <results.json> print the table of an earlier run
  clean                remove what killed runs left in the cluster
  version              print the version

Exit codes: 0 every attempt has a verdict and all known verdicts agree, 1 a verdict
differs from the known one, 2 an attempt has no verdict or something else went
wrong, 130 interrupted. "eval-runner run -h" lists the options.
`

func main() { os.Exit(command(os.Args[1:], os.Stdout, os.Stderr)) }

func command(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitProblem
	}
	commands := map[string]func([]string, io.Writer, io.Writer) (int, error){
		"run": run, "check": check, "table": table, "clean": clean,
		"version": func([]string, io.Writer, io.Writer) (int, error) {
			fmt.Fprintln(stdout, version)
			return exitOK, nil
		},
	}
	do, found := commands[args[0]]
	if !found {
		fmt.Fprint(stderr, usage)
		return exitProblem
	}
	code, err := do(args[1:], stdout, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		fmt.Fprintln(stderr, "eval-runner:", err)
	}
	return code
}

// connection has the options of every command that talks to the cluster.
type connection struct{ kubeconfig, context, namespace, as string }

func (c *connection) flags(f *flag.FlagSet) {
	f.StringVar(&c.kubeconfig, "kubeconfig", "", "kubeconfig file (default: $KUBECONFIG or ~/.kube/config)")
	f.StringVar(&c.context, "context", "", "context in the kubeconfig (default: the current one)")
	f.StringVar(&c.namespace, "namespace", "evals", "namespace for the Jobs")
	f.StringVar(&c.as, "as", "", "act as this user, for example system:serviceaccount:evals:eval-runner")
}

func (c *connection) client(parallel int) (*kube.Client, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = c.kubeconfig
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: c.context}).ClientConfig()
	if err != nil {
		return nil, err
	}
	config.Impersonate = rest.ImpersonationConfig{UserName: c.as}
	config.QPS, config.Burst = float32(20+10*parallel), 40+20*parallel
	api, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	return &kube.Client{API: api, Namespace: c.namespace}, nil
}

// parse allows options before and after the one argument.
func parse(f *flag.FlagSet, args []string, stderr io.Writer, wanted string) (string, error) {
	f.SetOutput(stderr)
	var rest []string
	for {
		if err := f.Parse(args); err != nil {
			return "", err
		}
		if f.NArg() == 0 {
			break
		}
		rest, args = append(rest, f.Arg(0)), f.Args()[1:]
	}
	if wanted == "" && len(rest) == 0 {
		return "", nil
	}
	if wanted == "" || len(rest) != 1 {
		return "", fmt.Errorf("usage: eval-runner %s %s [options]", f.Name(), wanted)
	}
	return rest[0], nil
}

func run(args []string, stdout, stderr io.Writer) (int, error) {
	f := flag.NewFlagSet("run", flag.ContinueOnError)
	var connect connection
	connect.flags(f)
	out := f.String("out", "", "folder for results.json and the logs (default: out/<run ID>)")
	only := f.String("task", "", "grade only these tasks, separated by commas")
	attempts := f.Int("attempts", 1, "attempts per solution")
	parallel := f.Int("parallel", 2, "attempts at the same time")
	retries := f.Int("retries", 2, "extra tries after a problem of the infrastructure")
	shimImage := f.String("shim-image", "eval-runner-shim:dev", "image with the shim")
	pullPatience := f.Duration("pull-patience", 45*time.Second, "how long an image may fail to be pulled")
	startPatience := f.Duration("start-patience", 5*time.Minute, "how long a pod may wait for a node")
	file, err := parse(f, args, stderr, "<suite.yaml>")
	if err != nil {
		return exitProblem, err
	}
	if *attempts < 1 || *parallel < 1 || *retries < 0 {
		return exitProblem, errors.New("attempts and parallel must be at least 1, retries at least 0")
	}
	s, err := suite.Load(file)
	if err != nil {
		return exitProblem, err
	}
	tasks, err := selectTasks(s, *only)
	if err != nil {
		return exitProblem, err
	}
	items, err := runner.Plan(s, tasks, *attempts)
	if err != nil {
		return exitProblem, err
	}
	client, err := connect.client(*parallel)
	if err != nil {
		return exitProblem, err
	}
	client.Patience = kube.Patience{ImagePull: *pullPatience, Start: *startPatience}

	// The first signal ends the run in order. After it the default is back, so a second one ends the program.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	record := &results.File{
		Schema: results.Schema, Tool: "eval-runner " + version, RunID: newRunID(), Suite: s.Name,
		Started: time.Now().UTC().Truncate(time.Second), Planned: len(items),
		Settings: results.Settings{Attempts: *attempts, Parallel: *parallel, Retries: *retries},
	}
	if record.Cluster, err = describeCluster(ctx, client); err != nil {
		return exitProblem, err
	}
	if *out == "" {
		*out = filepath.Join("out", record.RunID)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return exitProblem, err
	}
	fmt.Fprintf(stderr, "run %s: %d attempts, %d at the same time\n", record.RunID, len(items), *parallel)
	return execute(ctx, client, items, record, runner.Runner{
		Executor: client, Namespace: connect.namespace, RunID: record.RunID, ShimImage: *shimImage,
		Settings: record.Settings, Backoff: 2 * time.Second,
	}, *out, stdout, stderr)
}

func execute(ctx context.Context, client *kube.Client, items []runner.Item, file *results.File, r runner.Runner, out string, stdout, stderr io.Writer) (int, error) {
	started := time.Now()
	path := filepath.Join(out, "results.json")
	watching, stopWatching := context.WithCancel(context.Background())
	defer stopWatching()
	if err := client.Watch(watching, file.RunID); err != nil {
		return exitProblem, err
	}

	save := func() error {
		file.Finished = time.Now().UTC().Truncate(time.Second)
		file.Seconds = time.Since(started).Round(10 * time.Millisecond).Seconds()
		file.Count()
		return file.Save(path)
	}
	r.Logs = func(try *kube.Try, result *kube.Result) { saveLogs(out, try, result, stderr) }
	r.Finished = func(a results.Attempt) {
		fmt.Fprintf(stderr, "[%d/%d] %s/%s #%d: %s, %s (%.1f s)\n", len(file.Attempts)+1, len(items), a.Task, a.Solution, a.Attempt, a.Verdict, a.Reason, a.Seconds)
		file.Attempts = append(file.Attempts, a)
		// After every attempt, so that a crash of this program loses little.
		if err := save(); err != nil {
			fmt.Fprintln(stderr, "eval-runner: cannot save the results:", err)
		}
	}
	file.Attempts = r.Run(ctx, items)
	file.Interrupted = ctx.Err() != nil
	saved := save()
	file.Table(stdout)
	fmt.Fprintln(stderr, "results:", path)

	cleaning, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := client.Clean(cleaning, file.RunID); err != nil {
		return exitProblem, fmt.Errorf("clean-up: %w", errors.Join(err, saved))
	}
	switch {
	case saved != nil:
		return exitProblem, saved
	case file.Interrupted:
		return exitInterrupted, nil
	case file.Summary.Error > 0:
		return exitProblem, nil
	case file.Summary.Unexpected > 0:
		return exitUnexpected, nil
	}
	return exitOK, nil
}

func saveLogs(out string, try *kube.Try, result *kube.Result, stderr io.Writer) {
	folder := filepath.Join(out, "logs", try.Task.Name)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		fmt.Fprintln(stderr, "eval-runner:", err)
		return
	}
	for step, log := range result.Logs {
		name := fmt.Sprintf("%s.%d.try%d.%s.log", try.Solution, try.Attempt, try.Number, step)
		if err := os.WriteFile(filepath.Join(folder, name), log, 0o644); err != nil {
			fmt.Fprintln(stderr, "eval-runner:", err)
		}
	}
}

func selectTasks(s *suite.Suite, only string) (map[string]bool, error) {
	if only == "" {
		return nil, nil
	}
	tasks := map[string]bool{}
	for _, name := range strings.Split(only, ",") {
		if _, found := s.Task(name); !found {
			return nil, fmt.Errorf("there is no task %q", name)
		}
		tasks[name] = true
	}
	return tasks, nil
}

func describeCluster(ctx context.Context, client *kube.Client) (results.Cluster, error) {
	version, err := client.API.Discovery().ServerVersion()
	if err != nil {
		return results.Cluster{}, fmt.Errorf("cannot reach the cluster: %w", err)
	}
	cluster := results.Cluster{Kubernetes: version.GitVersion}
	// Only for the record. The runner may not be allowed to see the nodes.
	if nodes, err := client.API.CoreV1().Nodes().List(ctx, metav1.ListOptions{Limit: 1}); err == nil && len(nodes.Items) > 0 {
		cluster.Runtime = nodes.Items[0].Status.NodeInfo.ContainerRuntimeVersion
		cluster.Kernel = nodes.Items[0].Status.NodeInfo.KernelVersion
	}
	return cluster, nil
}

func newRunID() string {
	return time.Now().UTC().Format("060102-150405") + "-" + strings.ToLower(rand.Text()[:4])
}

func check(args []string, stdout, stderr io.Writer) (int, error) {
	file, err := parse(flag.NewFlagSet("check", flag.ContinueOnError), args, stderr, "<suite.yaml>")
	if err != nil {
		return exitProblem, err
	}
	s, err := suite.Load(file)
	if err != nil {
		return exitProblem, err
	}
	items, err := runner.Plan(s, nil, 1)
	if err != nil {
		return exitProblem, err
	}
	fmt.Fprintf(stdout, "%s: %d tasks, %d solutions\n", s.Name, len(s.Tasks), len(items))
	return exitOK, nil
}

func table(args []string, stdout, stderr io.Writer) (int, error) {
	path, err := parse(flag.NewFlagSet("table", flag.ContinueOnError), args, stderr, "<results.json>")
	if err != nil {
		return exitProblem, err
	}
	file, err := results.Load(path)
	if err != nil {
		return exitProblem, err
	}
	file.Table(stdout)
	return exitOK, nil
}

func clean(args []string, stdout, stderr io.Writer) (int, error) {
	f := flag.NewFlagSet("clean", flag.ContinueOnError)
	var connect connection
	connect.flags(f)
	runID := f.String("run", "", "only this run (default: all)")
	if _, err := parse(f, args, stderr, ""); err != nil {
		return exitProblem, err
	}
	client, err := connect.client(1)
	if err != nil {
		return exitProblem, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	count, err := client.Clean(ctx, *runID)
	if err != nil {
		return exitProblem, err
	}
	fmt.Fprintf(stdout, "removed %d Jobs\n", count)
	return exitOK, nil
}
